package mail

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
)

type gmailCourier struct {
	api     string
	http    *http.Client
	backoff time.Duration
	secrets connector.Secrets
}

func (c gmailCourier) accepts(size int) error {
	return remoteError(gmail.CheckSize(size))
}

func (c gmailCourier) open(ctx context.Context) (remote, error) {
	token, err := accessTokenFrom(ctx, c.secrets)
	if err != nil {
		return remote{}, err
	}
	return newRemote(c.api, c.http, token, c.backoff), nil
}

func (c gmailCourier) dial(ctx context.Context) (transport, error) {
	client, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	return gmailTransport{client: client}, nil
}

type gmailTransport struct {
	client remote
}

func (t gmailTransport) send(ctx context.Context, mail outgoingMail) error {
	err := t.client.SendMessage(ctx, mail.threadID, mail.raw)
	if errors.Is(err, gmail.ErrSendRefused) {
		return errors.Join(errSendRefused, err)
	}
	return err
}

func (t gmailTransport) sendAs(ctx context.Context) ([]Alias, error) {
	entries, err := t.client.SendAs(ctx)
	if err != nil {
		return nil, err
	}
	return aliasesOf(entries), nil
}

func (gmailTransport) keep(context.Context, string, []byte) error {
	return nil
}

func (gmailTransport) carriesBcc() bool {
	return true
}

func (gmailTransport) needsSentCopy() bool {
	return false
}

func (gmailTransport) close() {}
