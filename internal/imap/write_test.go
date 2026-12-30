package imap

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

var errCut = errors.New("connection cut")

type cutOnWrite struct {
	net.Conn
}

func (cutOnWrite) Write([]byte) (int, error) {
	return 0, errCut
}

func cutClient(t *testing.T) *Client {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { closeQuietly(server) })
	c := &Client{raw: client, conn: cutOnWrite{client}, stop: func() bool { return true }, command: time.Second}
	t.Cleanup(c.Close)
	return c
}

func TestACommandWhoseWriteFailsHasAnUnknownEffect(t *testing.T) {
	err := cutClient(t).SetFlag([]uint32{1}, FlagSeen, true)
	if _, uncertain := errors.AsType[*UncertainError](err); !uncertain || !errors.Is(err, errCut) {
		t.Fatalf("SetFlag on a cut connection = %v, want an uncertain effect that keeps its cause", err)
	}
}

func TestCopyUIDIsReadOnlyWhenItNamesTheMovedMessage(t *testing.T) {
	tagged := []value{{text: "T5"}, {text: "OK"}, {text: "[COPYUID 7 4 9]"}, {text: "Done"}}
	untagged := []value{{text: "*"}, {text: "OK"}, {text: "[COPYUID 7 4 9]"}, {text: "moved"}}
	cases := []struct {
		name  string
		reply commandReply
		uid   uint32
		want  CopyUID
	}{
		{name: "tagged", reply: commandReply{final: tagged}, uid: 4, want: CopyUID{Validity: 7, UID: 9, Found: true}},
		{name: "untagged", reply: commandReply{lines: [][]value{untagged}, final: tagged[:2]}, uid: 4, want: CopyUID{Validity: 7, UID: 9, Found: true}},
		{name: "another source", reply: commandReply{final: tagged}, uid: 5},
		{name: "absent", reply: commandReply{final: tagged[:2]}, uid: 4},
		{name: "short", reply: commandReply{final: []value{{text: "[COPYUID 7 4]"}}}, uid: 4},
		{name: "set", reply: commandReply{final: []value{{text: "[COPYUID 7 4:5 9:10]"}}}, uid: 4},
		{name: "zero validity", reply: commandReply{final: []value{{text: "[COPYUID 0 4 9]"}}}, uid: 4},
		{name: "zero target", reply: commandReply{final: []value{{text: "[COPYUID 7 4 0]"}}}, uid: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := copyUIDOf(tc.reply, tc.uid); got != tc.want {
				t.Fatalf("copyUIDOf = %+v, want %+v", got, tc.want)
			}
		})
	}
}

type appendScript func(reader *bufio.Reader, conn net.Conn)

func appendPair(t *testing.T, command time.Duration, script appendScript) *Client {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { closeQuietly(server) })
	go script(bufio.NewReader(server), server)
	c := &Client{raw: client, conn: client, reader: bufio.NewReader(client), stop: func() bool { return true }, command: command}
	t.Cleanup(c.Close)
	return c
}

func literalOf(command string) int {
	trimmed := strings.TrimRight(command, "\r\n")
	size, err := strconv.Atoi(trimmed[strings.LastIndex(trimmed, "{")+1 : len(trimmed)-1])
	if err != nil {
		return 0
	}
	return size
}

type appended struct {
	command string
	literal []byte
}

func answerAppend(reader *bufio.Reader, conn net.Conn, got chan<- appended, before string) {
	command, err := reader.ReadString('\n')
	if err != nil {
		return
	}
	if _, err := io.WriteString(conn, before); err != nil {
		return
	}
	literal := make([]byte, literalOf(command))
	if _, err := io.ReadFull(reader, literal); err != nil {
		return
	}
	if _, err := reader.ReadString('\n'); err != nil {
		return
	}
	got <- appended{command: command, literal: literal}
	if _, err := io.WriteString(conn, "T1 OK APPEND completed\r\n"); err != nil {
		return
	}
}

func receive(t *testing.T, got <-chan appended) appended {
	t.Helper()
	select {
	case sent := <-got:
		return sent
	case <-time.After(5 * time.Second):
		t.Fatal("the server never received the message")
	}
	return appended{}
}

func TestAppendStoresTheMessageAsReadWhole(t *testing.T) {
	message := bytes.Repeat([]byte("abcdefgh\r\n"), 20000)
	got := make(chan appended, 1)
	c := appendPair(t, time.Second, func(reader *bufio.Reader, conn net.Conn) {
		answerAppend(reader, conn, got, "+ go ahead\r\n")
	})
	if err := c.Append("Sent", message); err != nil {
		t.Fatalf("Append = %v", err)
	}
	sent := receive(t, got)
	command, literal := sent.command, sent.literal
	if !strings.Contains(command, `(\Seen)`) {
		t.Fatalf("command = %q, want the copy stored as read", command)
	}
	if !bytes.Equal(literal, message) {
		t.Fatalf("literal of %d bytes, want the %d bytes sent whole", len(literal), len(message))
	}
}

func TestAppendSkipsUntaggedLinesBeforeTheContinuation(t *testing.T) {
	got := make(chan appended, 1)
	c := appendPair(t, time.Second, func(reader *bufio.Reader, conn net.Conn) {
		answerAppend(reader, conn, got, "* 5 EXISTS\r\n+ go (\"open\r\n")
	})
	if err := c.Append("Sent", []byte("x\r\n")); err != nil {
		t.Fatalf("Append = %v, want the untagged line skipped", err)
	}
	if literal := receive(t, got).literal; string(literal) != "x\r\n" {
		t.Fatalf("literal = %q, want the message", literal)
	}
}

func TestAppendBoundsTheUntaggedLinesBeforeTheContinuation(t *testing.T) {
	c := appendPair(t, time.Second, func(reader *bufio.Reader, conn net.Conn) {
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		if _, err := io.WriteString(conn, strings.Repeat("* 1 RECENT\r\n", maxUntagged+1)); err != nil {
			return
		}
	})
	if err := c.Append("Sent", []byte("x\r\n")); !errors.Is(err, ErrOversized) {
		t.Fatalf("Append = %v, want ErrOversized", err)
	}
}

func TestAppendRearmsTheDeadlineBeforeTheFinalReply(t *testing.T) {
	const command = 500 * time.Millisecond
	c := appendPair(t, command, func(reader *bufio.Reader, conn net.Conn) {
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		time.Sleep(350 * time.Millisecond)
		if _, err := io.WriteString(conn, "+ go\r\n"); err != nil {
			return
		}
		time.Sleep(350 * time.Millisecond)
		literal := make([]byte, 1)
		if _, err := io.ReadFull(reader, literal); err != nil {
			return
		}
		time.Sleep(350 * time.Millisecond)
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		time.Sleep(350 * time.Millisecond)
		if _, err := io.WriteString(conn, "T1 OK APPEND completed\r\n"); err != nil {
			return
		}
	})
	if err := c.Append("Sent", []byte("x")); err != nil {
		t.Fatalf("Append = %v, want the final reply read within its own deadline", err)
	}
}
