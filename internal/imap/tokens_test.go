package imap

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func within(t *testing.T, call func() error) error {
	t.Helper()
	const limit = 3 * time.Second
	result := make(chan error, 1)
	go func() { result <- call() }()
	select {
	case err := <-result:
		return err
	case <-time.After(limit):
		t.Fatalf("the call did not return within %v", limit)
		return nil
	}
}

func TestIMAPStatusTextKeepsItsCodeAndItsRemainder(t *testing.T) {
	c := &Client{reader: bufio.NewReader(strings.NewReader("* OK [UIDVALIDITY 7] Dossier (vide) \"x\" fin\r\n")), left: commandBytes}
	line, err := c.readLine()
	if err != nil {
		t.Fatal(err)
	}
	code := responseCode(line)
	if code.name != "UIDVALIDITY" || code.argument != "7" {
		t.Fatalf("response code = %+v, want UIDVALIDITY 7", code)
	}
	if got := line[len(line)-1].text; got != `Dossier (vide) "x" fin` {
		t.Fatalf("status remainder = %q", got)
	}
}

func TestIMAPStatusTextOverItsLimitIsRefused(t *testing.T) {
	long := "* OK " + strings.Repeat("a", maxQuoted+1) + "\r\n"
	c := &Client{reader: bufio.NewReader(strings.NewReader(long)), left: commandBytes}
	if _, err := c.readLine(); !errors.Is(err, ErrOversized) {
		t.Fatalf("readLine = %v, want ErrOversized", err)
	}
}

func TestIMAPHostileServerCannotSendEndlessLines(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { closeQuietly(client); closeQuietly(server) })
	go func() {
		reader := bufio.NewReader(server)
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		for range maxLines + 10 {
			if _, err := io.WriteString(server, "* 1 EXISTS\r\n"); err != nil {
				return
			}
		}
	}()
	c := &Client{raw: client, conn: client, reader: bufio.NewReader(client), stop: func() bool { return true }, command: 5 * time.Second}
	err := within(t, func() error {
		_, runErr := c.run("NOOP")
		return runErr
	})
	if !errors.Is(err, ErrOversized) {
		t.Fatalf("run = %v, want ErrOversized after the line cap", err)
	}
}

func TestIMAPHostileServerCannotSendEndlessValues(t *testing.T) {
	line := "* " + strings.Repeat("a ", maxValues+10) + "\r\n"
	c := &Client{reader: bufio.NewReader(strings.NewReader(line)), left: commandBytes}
	if _, err := c.readLine(); !errors.Is(err, ErrOversized) {
		t.Fatalf("readLine = %v, want ErrOversized after the value cap", err)
	}
}

func FuzzIMAPReader(f *testing.F) {
	f.Add([]byte("* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n"))
	f.Add([]byte("* OK [UIDVALIDITY 1] x\r\n"))
	f.Add([]byte("* 1 FETCH (BODY[HEADER.FIELDS (FROM)]<0> {3}\r\nabc)\r\n"))
	f.Add([]byte("* LIST (\\HasNoChildren) \"/\" {4}\r\nINBOX\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &Client{reader: bufio.NewReader(bytes.NewReader(data))}
		for range 64 {
			c.left, c.values = commandBytes, 0
			if _, err := c.readLine(); err != nil {
				return
			}
			if c.values > maxValues {
				t.Fatalf("values = %d, above the cap %d", c.values, maxValues)
			}
		}
	})
}

func TestListNestingUpToTheDepthIsRead(t *testing.T) {
	line := "* " + strings.Repeat("(", maxDepth) + strings.Repeat(")", maxDepth) + "\r\n"
	c := &Client{reader: bufio.NewReader(strings.NewReader(line)), left: commandBytes}
	if _, err := c.readLine(); err != nil {
		t.Fatalf("readLine = %v, want the nesting at the depth to be read", err)
	}
}

func TestListNestingBeyondTheDepthIsRefused(t *testing.T) {
	line := "* " + strings.Repeat("(", maxDepth+1) + strings.Repeat(")", maxDepth+1) + "\r\n"
	c := &Client{reader: bufio.NewReader(strings.NewReader(line)), left: commandBytes}
	if _, err := c.readLine(); !errors.Is(err, ErrOversized) {
		t.Fatalf("readLine = %v, want ErrOversized beyond the depth", err)
	}
}

type headerThenStall struct {
	header   string
	served   bool
	consumed bool
}

func (r *headerThenStall) Read(p []byte) (int, error) {
	if !r.served {
		r.served = true
		return copy(p, r.header), nil
	}
	r.consumed = true
	return 0, io.EOF
}

func TestLiteralLargerThanTheBudgetIsRefusedBeforeItIsRead(t *testing.T) {
	source := &headerThenStall{header: "* {20}\r\n"}
	c := &Client{reader: bufio.NewReader(source), left: 12}
	if _, err := c.readLine(); !errors.Is(err, ErrOversized) {
		t.Fatalf("readLine = %v, want ErrOversized for a literal over the budget", err)
	}
	if source.consumed {
		t.Fatal("the literal over the budget was read from the connection, want it refused first")
	}
}

func TestLiteralWithinTheBudgetIsKept(t *testing.T) {
	line := "* {5}\r\nhello\r\n"
	c := &Client{reader: bufio.NewReader(strings.NewReader(line)), left: commandBytes}
	values, err := c.readLine()
	if err != nil {
		t.Fatal(err)
	}
	if got := values[1].text; got != "hello" {
		t.Fatalf("literal = %q, want hello", got)
	}
}
