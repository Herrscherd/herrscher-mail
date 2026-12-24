package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	draftsDir           = "drafts"
	draftFilesSuffix    = ".files"
	draftCopyPrefix     = ".copy-"
	maxDraftBody        = 256 << 10
	maxDraftAttachments = 20
	maxAttachmentBytes  = 25 << 20
	draftIDBytes        = 16
	operationDrafts     = "drafts"
	operationDraftRead  = "draft-read"
	operationAttach     = "attach"
	operationDetach     = "detach"
	operationDiscard    = "discard"
	operationCheck      = "check"
	paramReply          = "reply"
	paramAll            = "all"
	paramFrom           = "from"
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

// Draft is a message written locally and never sent. It stays on this machine: the provider only learns of it when it is sent.
type Draft struct {
	ID          string            `json:"id"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	Cc          string            `json:"cc"`
	Bcc         string            `json:"bcc"`
	Subject     string            `json:"subject"`
	Body        string            `json:"body"`
	ReplyTo     string            `json:"reply_to"`
	InReplyTo   string            `json:"in_reply_to"`
	References  string            `json:"references"`
	Attachments []draftAttachment `json:"attachments"`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
}

type draftAttachment struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func newDraft(identifier string) Draft {
	now := time.Now().UTC()
	return Draft{ID: identifier, Created: now, Updated: now}
}

func newDraftID() (string, error) {
	raw := make([]byte, draftIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (d *Draft) excludedBy(exclusions exclusions) bool {
	return exclusions.excludes(d.From, d.To, d.Cc, d.Bcc)
}

func (d *Draft) attachment(name string) (int, bool) {
	index := slices.IndexFunc(d.Attachments, func(item draftAttachment) bool { return item.Name == name })
	return index, index >= 0
}

func (d *Draft) setAttachment(item draftAttachment) {
	index, found := d.attachment(item.Name)
	if found {
		d.Attachments[index] = item
		return
	}
	d.Attachments = append(d.Attachments, item)
}

func (d *Draft) dropAttachment(name string) bool {
	index, found := d.attachment(name)
	if !found {
		return false
	}
	d.Attachments = slices.Delete(d.Attachments, index, index+1)
	return true
}

func draftFile(identifier string) string {
	return filepath.Join(draftsDir, identifier+".json")
}

func draftFilesDir(identifier string) string {
	return filepath.Join(draftsDir, identifier+draftFilesSuffix)
}

func draftStore(root string) *library {
	return &library{root: root, entries: make(map[string]Message), broken: make(map[string]bool)}
}

func (l *library) draftIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(l.root, draftsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		identifier, isDraft := stripJSON(entry.Name())
		if isDraft && validMessageID(identifier) {
			ids = append(ids, identifier)
		}
	}
	return ids, nil
}

func (l *library) loadDraft(identifier string) (Draft, error) {
	var draft Draft
	if !validMessageID(identifier) {
		return draft, ErrNoDraft
	}
	found, err := l.readJSON(draftFile(identifier), &draft)
	if errors.Is(err, errCorrupt) {
		return draft, ErrUnreadableDraft
	}
	if errors.Is(err, os.ErrNotExist) || (err == nil && !found) {
		return draft, ErrNoDraft
	}
	return draft, err
}

func (l *library) saveDraft(draft Draft) error {
	if err := os.MkdirAll(filepath.Join(l.root, draftsDir), storeDirMode); err != nil {
		return err
	}
	return l.writeJSON(draftFile(draft.ID), draft)
}

func (l *library) discardDraft(identifier string) error {
	if err := l.removeFile(draftFile(identifier)); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(l.root, draftFilesDir(identifier)))
}

func (l *library) storeAttachment(identifier, name string, source io.Reader) (int64, error) {
	dir := filepath.Join(l.root, draftFilesDir(identifier))
	if err := os.MkdirAll(dir, storeDirMode); err != nil {
		return 0, err
	}
	temporary, err := os.CreateTemp(dir, draftCopyPrefix+"*")
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(temporary, io.LimitReader(source, maxAttachmentBytes+1))
	if copyErr == nil && written > maxAttachmentBytes {
		copyErr = contracts.ErrConnectorTooLarge
	}
	if copyErr != nil {
		return 0, errors.Join(copyErr, closeAndRemove(temporary))
	}
	if err := temporary.Sync(); err != nil {
		return 0, errors.Join(err, closeAndRemove(temporary))
	}
	if err := temporary.Close(); err != nil {
		return 0, errors.Join(err, os.Remove(temporary.Name()))
	}
	if err := os.Rename(temporary.Name(), filepath.Join(dir, name)); err != nil {
		return 0, errors.Join(err, os.Remove(temporary.Name()))
	}
	return written, nil
}

func (l *library) removeAttachment(identifier, name string) error {
	return l.removeFile(filepath.Join(draftFilesDir(identifier), name))
}

func attachmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "", name == ".", name == "..", strings.HasPrefix(name, "."):
		return "", ErrBadAttachmentName
	case len(name) > maxFieldBytes, strings.ContainsAny(name, `/\:`), strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", ErrBadAttachmentName
	}
	return name, nil
}

func checkLine(value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return ErrHeaderBreak
	}
	return nil
}

func checkAddresses(list string) error {
	if err := checkLine(list); err != nil {
		return err
	}
	if strings.TrimSpace(list) == "" {
		return nil
	}
	if _, err := mail.ParseAddressList(list); err != nil {
		return ErrBadAddress
	}
	return nil
}

func (d *Draft) validate() error {
	for _, header := range []string{d.From, d.To, d.Cc, d.Bcc} {
		if err := checkAddresses(header); err != nil {
			return err
		}
	}
	if err := checkLine(d.Subject); err != nil {
		return err
	}
	if len(d.Subject) > maxFieldBytes {
		return ErrFieldTooLarge
	}
	if len(d.Body) > maxDraftBody {
		return ErrBodyTooLarge
	}
	return nil
}
