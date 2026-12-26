package mail

import (
	"context"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
)

type imapLink struct {
	client *imap.Client
}

func dialIMAP(ctx context.Context, settings imapSettings) (*imapLink, error) {
	client, err := imap.Dial(ctx, settings.config())
	if err != nil {
		return nil, translateIMAPError(err)
	}
	return &imapLink{client: client}, nil
}

func (l *imapLink) close() {
	l.client.Close()
}

func (l *imapLink) login(user, password string) error {
	return translateIMAPError(l.client.Login(user, password))
}

func (l *imapLink) logout() {
	_ = l.client.Logout()
}

func (l *imapLink) list() ([]imap.Folder, error) {
	folders, err := l.client.List()
	return folders, translateIMAPError(err)
}

func (l *imapLink) examine(name string) (imap.Selection, error) {
	selection, err := l.client.Examine(name)
	return selection, translateIMAPError(err)
}

func (l *imapLink) searchAll() ([]uint32, error) {
	uids, err := l.client.SearchAll()
	return uids, translateIMAPError(err)
}

func (l *imapLink) fetchHeaders(uids []uint32) ([]imap.Fetch, error) {
	records, err := l.client.FetchHeaders(uids)
	return records, translateIMAPError(err)
}

func (l *imapLink) fetchAddresses(uid uint32) (imap.Section, bool, error) {
	section, found, err := l.client.FetchAddresses(uid)
	return section, found, translateIMAPError(err)
}

func (l *imapLink) fetchBody(uid uint32) (imap.Section, bool, error) {
	section, found, err := l.client.FetchBody(uid)
	return section, found, translateIMAPError(err)
}

func (l *imapLink) fetchFlags(uids []uint32, since uint64) ([]imap.Fetch, error) {
	records, err := l.client.FetchFlags(uids, since)
	return records, translateIMAPError(err)
}
