package mail

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type provider interface {
	pass(ctx context.Context, lib *library, between func()) (complete bool, err error)
	ownAddress(lib *library) (string, error)
	selfAddresses(lib *library) ([]string, error)
	sendable() bool
	checkRule(change mailbox.Change) error
	writer(ctx context.Context, lib *library, change mailbox.Change) (labelWriter, func(), error)
	liveCopies(lib *library) (func(mailbox.Message) bool, error)
	knownAliases(lib *library) ([]Alias, error)
	refreshSenders(ctx context.Context, link transport, lib *library) error
	courier() courier
	attachmentContent(ctx context.Context, lib *library, message mailbox.Message, part mailbox.Attachment) (attachmentBytes, error)
}

type providerDeps struct {
	root       string
	exclusions mailbox.Exclusions
	guards     *guardTable
	clock      func() time.Time
	examinable int
	secrets    connector.Secrets
	courier    gmailCourier
}

type gmailProvider struct {
	gmail      gmailCourier
	root       string
	exclusions mailbox.Exclusions
	guards     *guardTable
	clock      func() time.Time
}

func (p gmailProvider) pass(ctx context.Context, lib *library, between func()) (bool, error) {
	client, err := p.gmail.open(ctx)
	if err != nil {
		return false, err
	}
	gmailPass, err := newGmailSync(lib, p.exclusions, client.WithBudget(requestsPerPass), p.guards.of(p.root), p.clock)
	if err != nil {
		return false, err
	}
	gmailPass.between = between
	err = gmailPass.run(ctx)
	return !gmailPass.partial, err
}

func (gmailProvider) ownAddress(lib *library) (string, error) {
	var state syncState
	found, err := lib.ReadJSON(syncFile, &state)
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

func (p gmailProvider) selfAddresses(lib *library) ([]string, error) {
	own, err := p.ownAddress(lib)
	if err != nil {
		return nil, err
	}
	known, err := knownAliasesIn(lib)
	if err != nil {
		return nil, err
	}
	addresses := make([]string, 0, len(known)+1)
	if own != "" {
		addresses = append(addresses, own)
	}
	for _, alias := range known {
		addresses = append(addresses, alias.Address)
	}
	return addresses, nil
}

func (gmailProvider) sendable() bool {
	return true
}

func (gmailProvider) checkRule(mailbox.Change) error {
	return nil
}

func (p gmailProvider) writer(ctx context.Context, _ *library, _ mailbox.Change) (labelWriter, func(), error) {
	client, err := p.gmail.open(ctx)
	if err != nil {
		return nil, nil, errors.Join(connector.ErrUnsent, err)
	}
	return client, func() {}, nil
}

func (gmailProvider) liveCopies(*library) (func(mailbox.Message) bool, error) {
	return func(mailbox.Message) bool { return true }, nil
}

func (p gmailProvider) knownAliases(lib *library) ([]Alias, error) {
	return knownAliasesIn(lib)
}

func (p gmailProvider) refreshSenders(ctx context.Context, link transport, lib *library) error {
	return refreshAliasesWith(ctx, link, lib)
}

func (p gmailProvider) courier() courier {
	return p.gmail
}

type imapProvider struct {
	settings   imapSettings
	secrets    connector.Secrets
	root       string
	exclusions mailbox.Exclusions
	guards     *guardTable
	clock      func() time.Time
	examinable int
}

func (p *imapProvider) ownAddress(*library) (string, error) {
	return p.settings.address, nil
}

func (p *imapProvider) selfAddresses(*library) ([]string, error) {
	return append([]string{p.settings.address}, p.settings.aliases...), nil
}

func (p *imapProvider) checkRule(change mailbox.Change) error {
	_, err := planIMAP(change)
	return err
}

func (p *imapProvider) sendable() bool {
	return p.settings.smtp.configured
}

func (p *imapProvider) courier() courier {
	return smtpCourier{mailbox: p}
}

func (p *imapProvider) knownAliases(*library) ([]Alias, error) {
	aliases := []Alias{{Address: p.settings.address, Primary: true}}
	for _, address := range p.settings.aliases {
		aliases = append(aliases, Alias{Address: address, Verification: verificationAccepted})
	}
	return aliases, nil
}

func (p *imapProvider) refreshSenders(context.Context, transport, *library) error {
	return nil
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

func providerFor(config connector.Config, deps providerDeps) (provider, error) {
	if config.Kind != kindIMAP {
		return gmailProvider{gmail: deps.courier, root: deps.root, exclusions: deps.exclusions, guards: deps.guards, clock: deps.clock}, nil
	}
	settings, err := parseIMAPSettings(config.Settings)
	if err != nil {
		return nil, err
	}
	return &imapProvider{settings: settings, secrets: deps.secrets, root: deps.root, exclusions: deps.exclusions, guards: deps.guards, clock: deps.clock, examinable: deps.examinable}, nil
}

func (a *account) refuseSends() error {
	if a.provider.sendable() {
		return nil
	}
	return unsent(ErrIMAPReadOnly)
}
