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

type transport interface {
	send(ctx context.Context, threadID string, raw []byte) error
	sendAs(ctx context.Context) ([]Alias, error)
}
