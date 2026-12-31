package mail

import (
	"context"
	"errors"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const rawAttachmentBytes = 2 * mailbox.MaxAttachmentBytes

type attachmentBytes struct {
	Type    string
	Charset string
	Data    []byte
}

func (p gmailProvider) attachmentContent(ctx context.Context, _ *library, message mailbox.Message, part mailbox.Attachment) (attachmentBytes, error) {
	client, err := p.gmail.open(ctx)
	if err != nil {
		return attachmentBytes{}, err
	}
	content, err := client.Attachment(ctx, message.ID, part.Part, mailbox.MaxAttachmentBytes)
	if err != nil {
		return attachmentBytes{}, gmailAttachmentError(err)
	}
	return attachmentBytes{Type: content.Type, Charset: content.Charset, Data: content.Data}, nil
}

func gmailAttachmentError(err error) error {
	if errors.Is(err, gmail.ErrNoPart) {
		return ErrAttachmentGone
	}
	if tooLarge, found := errors.AsType[gmail.AttachmentTooLargeError](err); found {
		return attachmentTooLargeError{size: tooLarge.Size, limit: tooLarge.Limit}
	}
	if isNotFound(err) {
		return ErrMessageGone
	}
	return err
}

func (p *imapProvider) attachmentContent(ctx context.Context, lib *library, message mailbox.Message, part mailbox.Attachment) (attachmentBytes, error) {
	if part.Size > mailbox.MaxAttachmentBytes {
		return attachmentBytes{}, attachmentTooLargeError{size: part.Size, limit: mailbox.MaxAttachmentBytes}
	}
	place, known, err := p.place(lib, message.ID)
	if err != nil {
		return attachmentBytes{}, err
	}
	if !known {
		return attachmentBytes{}, ErrMessageGone
	}
	link, err := p.connect(ctx)
	if err != nil {
		return attachmentBytes{}, err
	}
	defer link.close()
	defer link.logout()
	selection, err := link.examine(place.folder)
	if err != nil {
		return attachmentBytes{}, err
	}
	if selection.Validity != place.validity {
		return attachmentBytes{}, ErrIMAPValidity
	}
	section, present, err := link.fetchPart(place.uid, part.Part, rawAttachmentBytes)
	if err != nil {
		return attachmentBytes{}, err
	}
	switch {
	case !present:
		return attachmentBytes{}, ErrMessageGone
	case section.Missing:
		return attachmentBytes{}, ErrAttachmentGone
	case section.Truncated:
		return attachmentBytes{}, attachmentTooLargeError{size: part.Size, limit: mailbox.MaxAttachmentBytes}
	}
	decoded, err := mimetext.DecodePart([]byte(section.Header), []byte(section.Body), mailbox.MaxAttachmentBytes)
	switch {
	case errors.Is(err, mimetext.ErrPartTooLarge):
		return attachmentBytes{}, attachmentTooLargeError{size: part.Size, limit: mailbox.MaxAttachmentBytes}
	case err != nil:
		return attachmentBytes{}, ErrAttachmentUnreadable
	}
	return attachmentBytes{Type: decoded.Type, Charset: decoded.Charset, Data: decoded.Data}, nil
}

func (p *imapProvider) place(lib *library, identity string) (imapPlace, bool, error) {
	var place imapPlace
	var known bool
	err := p.guards.of(p.root).hold(func() error {
		places, err := lib.imapPlaces()
		if err != nil {
			return err
		}
		place, known = places[identity]
		return nil
	})
	return place, known, err
}
