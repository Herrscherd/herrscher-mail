package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	draftsDir           = "drafts"
	draftFilesSuffix    = ".files"
	draftCopyPrefix     = ".copy-"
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
	replySubjectPrefix  = "re:"
)

const staleCopyAge = time.Hour

func newDraftID() (string, error) {
	raw := make([]byte, draftIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func draftFile(identifier string) string {
	return filepath.Join(draftsDir, identifier+".json")
}

func draftFilesDir(identifier string) string {
	return filepath.Join(draftsDir, identifier+draftFilesSuffix)
}

func draftStore(root string) *library {
	return newLibrary(root, disk.OSFiles())
}

func (l *library) draftIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(l.Root(), draftsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		identifier, isDraft := disk.StripJSON(entry.Name())
		if isDraft && mailbox.ValidMessageID(identifier) {
			ids = append(ids, identifier)
		}
	}
	return ids, nil
}

func (l *library) loadDraft(identifier string) (mailbox.Draft, error) {
	var draft mailbox.Draft
	if !mailbox.ValidMessageID(identifier) {
		return draft, ErrNoDraft
	}
	found, err := l.ReadJSON(draftFile(identifier), &draft)
	if errors.Is(err, disk.ErrCorrupt) {
		return draft, ErrUnreadableDraft
	}
	if errors.Is(err, os.ErrNotExist) || (err == nil && !found) {
		return draft, ErrNoDraft
	}
	return draft, err
}

func (l *library) saveDraft(draft mailbox.Draft) error {
	if err := os.MkdirAll(filepath.Join(l.Root(), draftsDir), disk.DirMode); err != nil {
		return err
	}
	return l.WriteJSON(draftFile(draft.ID), draft)
}

func (l *library) discardDraft(identifier string) error {
	if err := l.RemoveTree(filepath.Join(l.Root(), draftFilesDir(identifier))); err != nil {
		return err
	}
	return l.RemoveFile(draftFile(identifier))
}

type stagedAttachment struct {
	path string
	size int64
}

func (l *library) stageAttachment(identifier string, source io.Reader) (stagedAttachment, error) {
	dir := filepath.Join(l.Root(), draftFilesDir(identifier))
	if err := os.MkdirAll(dir, disk.DirMode); err != nil {
		return stagedAttachment{}, err
	}
	temporary, err := os.CreateTemp(dir, draftCopyPrefix+"*")
	if err != nil {
		return stagedAttachment{}, err
	}
	written, copyErr := io.Copy(temporary, io.LimitReader(source, mailbox.MaxAttachmentBytes+1))
	if copyErr == nil && written > mailbox.MaxAttachmentBytes {
		copyErr = contracts.ErrConnectorTooLarge
	}
	if copyErr != nil {
		return stagedAttachment{}, errors.Join(copyErr, disk.CloseAndRemove(temporary))
	}
	if syncErr := temporary.Sync(); syncErr != nil {
		return stagedAttachment{}, errors.Join(syncErr, disk.CloseAndRemove(temporary))
	}
	if closeErr := temporary.Close(); closeErr != nil {
		return stagedAttachment{}, errors.Join(closeErr, os.Remove(temporary.Name()))
	}
	return stagedAttachment{path: temporary.Name(), size: written}, nil
}

func (l *library) placeStaged(identifier, staged, file string) error {
	return os.Rename(staged, filepath.Join(l.Root(), draftFilesDir(identifier), file))
}

func (l *library) removeAttachment(identifier, file string) error {
	return l.RemoveFile(filepath.Join(draftFilesDir(identifier), file))
}

func (l *library) sweepAttachments(identifier string, draft mailbox.Draft) {
	dir := filepath.Join(l.Root(), draftFilesDir(identifier))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if draft.HoldsFile(entry.Name()) || isLiveCopy(entry) {
			continue
		}
		if err := removeIfPresent(filepath.Join(dir, entry.Name())); err != nil {
			continue
		}
	}
}

func isLiveCopy(entry os.DirEntry) bool {
	if !strings.HasPrefix(entry.Name(), draftCopyPrefix) {
		return false
	}
	info, err := entry.Info()
	return err == nil && time.Since(info.ModTime()) < staleCopyAge
}

func (l *library) removeFilesDirIfEmpty(identifier string) error {
	dir := filepath.Join(l.Root(), draftFilesDir(identifier))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(entries) > 0 {
		return err
	}
	return removeIfPresent(dir)
}

func removeIfPresent(path string) error {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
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
