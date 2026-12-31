package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	draftIDBytes        = 16
	operationDrafts     = "drafts"
	operationDraftRead  = "draft-read"
	operationAttach     = "attach"
	operationDetach     = "detach"
	operationDiscard    = "discard"
	operationCheck      = "check"
	paramReply          = "reply"
	paramAll            = "all"
	paramCc             = "cc"
	paramBcc            = "bcc"
	paramSubject        = "subject"
	paramBody           = "body"
	paramRecipients     = "to"
	paramAttachmentName = "name"
	paramFile           = "file"
	helpDraftID         = "mail.param.draft_id"
	allRecipientsValue  = "true"
)

func newDraftID() (string, error) {
	raw := make([]byte, draftIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func draftStore(root string) *library {
	return newLibrary(root, disk.OSFiles())
}

func (l *library) Draft(identifier string) (mailbox.Draft, error) {
	draft, err := l.Store.Draft(identifier)
	return draft, draftRefusal(err)
}

func draftRefusal(err error) error {
	if errors.Is(err, mailbox.ErrAbsent) {
		return ErrNoDraft
	}
	if _, unreadable := errors.AsType[*mailbox.UnreadableError](err); unreadable {
		return ErrUnreadableDraft
	}
	return err
}

func (l *library) StageAttachment(identifier string, source io.Reader) (disk.StagedAttachment, error) {
	staged, err := l.Store.StageAttachment(identifier, source)
	if oversized, found := errors.AsType[*disk.AttachmentTooLargeError](err); found {
		return disk.StagedAttachment{}, errors.Join(connector.ErrTooLarge, oversized.Cleanup)
	}
	return staged, err
}

func validateDraft(draft mailbox.Draft) error {
	return refusalError(draft.Validate())
}

func refusalError(err error) error {
	var refusal *mailbox.RefusalError
	if !errors.As(err, &refusal) {
		return err
	}
	switch refusal.Reason {
	case mailbox.ReasonHeaderBreak:
		return ErrHeaderBreak
	case mailbox.ReasonBadAddress:
		return ErrBadAddress
	case mailbox.ReasonBadReference:
		return ErrBadReference
	case mailbox.ReasonFieldTooLarge:
		return fieldError{field: headerName(refusal.Field)}
	case mailbox.ReasonBodyTooLarge:
		return ErrBodyTooLarge
	case mailbox.ReasonBadAttachmentName:
		return ErrBadAttachmentName
	case mailbox.ReasonCopyUnparsable:
		return ErrCopyRecipients
	case mailbox.ReasonBadLink:
		return err
	}
	return err
}

func headerName(field mailbox.Field) string {
	switch field {
	case mailbox.FieldFrom:
		return mimetext.HeaderFrom
	case mailbox.FieldTo:
		return mimetext.HeaderTo
	case mailbox.FieldCc:
		return mimetext.HeaderCc
	case mailbox.FieldBcc:
		return mimetext.HeaderBcc
	case mailbox.FieldSubject:
		return mimetext.HeaderSubject
	}
	return string(field)
}
