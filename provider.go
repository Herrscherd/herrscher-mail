package mail

import (
	"context"
	"errors"
	"os"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type provider interface {
	pass(ctx context.Context, a *account, lib *library, between func()) error
	ownAddress(a *account) (string, error)
	writable() bool
}

type gmailProvider struct{}

func (gmailProvider) pass(ctx context.Context, acct *account, lib *library, between func()) error {
	token, err := acct.accessToken(ctx)
	if err != nil {
		return err
	}
	client := gmailClient{base: acct.api, http: acct.http, token: token, backoff: acct.backoff}
	gmailPass, err := newGmailSync(lib, acct.exclusions, client, acct.guards.of(acct.root))
	if err != nil {
		return err
	}
	gmailPass.between = between
	return gmailPass.run(ctx)
}

func (gmailProvider) ownAddress(acct *account) (string, error) {
	var state syncState
	found, err := acct.draftStore().readJSON(syncFile, &state)
	if errors.Is(err, errCorrupt) || errors.Is(err, os.ErrNotExist) {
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

type imapProvider struct {
	settings imapSettings
}

func (p *imapProvider) pass(ctx context.Context, a *account, lib *library, _ func()) error {
	return a.imapPass(ctx, lib, p.settings)
}

func (p *imapProvider) ownAddress(*account) (string, error) {
	return p.settings.address, nil
}

func (p *imapProvider) writable() bool {
	return false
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
