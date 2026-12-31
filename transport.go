package mail

import (
	"context"
	"errors"
)

var errSendRefused = errors.New("the server refused the message before storing it")

type courier interface {
	accepts(size int) error
	dial(ctx context.Context) (transport, error)
}

type outgoingMail struct {
	threadID   string
	from       string
	recipients []string
	raw        []byte
}

type transport interface {
	send(ctx context.Context, mail outgoingMail) error
	keep(ctx context.Context, messageID string, raw []byte) error
	sendAs(ctx context.Context) ([]Alias, error)
	carriesBcc() bool
	needsSentCopy() bool
	close()
}
