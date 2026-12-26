package mail

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	fallbackMessageHost = "herrscher.invalid"
	mimeBoundaryPrefix  = "herrscher-"
)

func buildOutgoing(draft mailbox.Draft, files []mimetext.File, messageID string, sentAt time.Time, withBcc bool) (mimetext.Composed, error) {
	outgoing := mimetext.Outgoing{
		From:       draft.From,
		To:         draft.To,
		Cc:         draft.Cc,
		Bcc:        draft.Bcc,
		Subject:    draft.Subject,
		Body:       draft.Body,
		InReplyTo:  draft.InReplyTo,
		References: draft.References,
		Date:       sentAt,
		MessageID:  messageID,
		Files:      files,
		WithBcc:    withBcc,
	}
	if len(files) > 0 {
		boundary, err := newBoundary()
		if err != nil {
			return mimetext.Composed{}, err
		}
		outgoing.Boundary = boundary
	}
	composed, err := mimetext.Compose(outgoing)
	var tooLong mimetext.HeaderTooLongError
	switch {
	case errors.Is(err, mimetext.ErrAddressList):
		return mimetext.Composed{}, ErrBadAddress
	case errors.As(err, &tooLong):
		return mimetext.Composed{}, fieldError{field: tooLong.Header}
	}
	return composed, err
}

func newBoundary() (string, error) {
	identifier, err := newDraftID()
	if err != nil {
		return "", err
	}
	return mimeBoundaryPrefix + identifier, nil
}

func newMessageID(from string) (string, error) {
	identifier, err := newDraftID()
	if err != nil {
		return "", err
	}
	host := fallbackMessageHost
	if address, parseErr := mail.ParseAddress(from); parseErr == nil {
		if at := strings.LastIndexByte(address.Address, '@'); at >= 0 && at < len(address.Address)-1 {
			host = address.Address[at+1:]
		}
	}
	return fmt.Sprintf("<%s@%s>", identifier, host), nil
}
