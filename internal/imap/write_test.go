package imap

import (
	"errors"
	"net"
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
