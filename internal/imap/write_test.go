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
