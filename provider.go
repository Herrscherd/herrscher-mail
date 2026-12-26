package mail

import (
	"context"
	"errors"
	"os"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type provider interface {
	pass(ctx context.Context, a *account, lib *library, between func()) (complete bool, err error)
	ownAddress(a *account) (string, error)
	selfAddresses(a *account) ([]string, error)
	writable() bool
	liveCopies(lib *library) (func(mailbox.Message) bool, error)
}

type gmailProvider struct{}

func (gmailProvider) pass(ctx context.Context, acct *account, lib *library, between func()) (bool, error) {
	token, err := acct.accessToken(ctx)
	if err != nil {
		return false, err
	}
	client := gmailClient{base: acct.api, http: acct.http, token: token, backoff: acct.backoff}
	gmailPass, err := newGmailSync(lib, acct.exclusions, client, acct.guards.of(acct.root), acct.clock)
	if err != nil {
		return false, err
	}
	gmailPass.between = between
	err = gmailPass.run(ctx)
	return !gmailPass.partial, err
}

func (gmailProvider) ownAddress(acct *account) (string, error) {
	var state syncState
	found, err := acct.draftStore().ReadJSON(syncFile, &state)
	if errors.Is(err, disk.ErrCorrupt) || errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return state.Address, nil
}

func (gmailProvider) writable() bool {
	return true
}

func (gmailProvider) liveCopies(*library) (func(mailbox.Message) bool, error) {
	return func(mailbox.Message) bool { return true }, nil
}

type imapProvider struct {
	settings imapSettings
}

func (p *imapProvider) pass(ctx context.Context, a *account, lib *library, _ func()) (bool, error) {
	return a.imapPass(ctx, lib, p.settings)
}

func (p *imapProvider) ownAddress(*account) (string, error) {
	return p.settings.address, nil
}

func (p *imapProvider) selfAddresses(*account) ([]string, error) {
	return append([]string{p.settings.address}, p.settings.aliases...), nil
}

func (p *imapProvider) writable() bool {
	return false
}

func (p *imapProvider) liveCopies(lib *library) (func(mailbox.Message) bool, error) {
	state, err := lib.imapState()
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool)
	for _, folder := range state.Folders {
		for _, identity := range folder.Known {
			known[identity] = true
		}
	}
	return func(message mailbox.Message) bool { return known[message.ID] }, nil
}

func providerFor(config contracts.ConnectorConfig) (provider, error) {
	if config.Kind != kindIMAP {
		return gmailProvider{}, nil
	}
	settings, err := parseIMAPSettings(config.Settings)
	if err != nil {
		return nil, err
	}
	return &imapProvider{settings: settings}, nil
}

func (a *account) refuseWrites() error {
	if a.provider.writable() {
		return nil
	}
	return unsent(ErrIMAPReadOnly)
}
