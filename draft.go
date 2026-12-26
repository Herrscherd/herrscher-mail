package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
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

const identifierPattern = `<[^<>\s\p{Cc}]+>`

var (
	messageReference = regexp.MustCompile("^" + identifierPattern + "$")
	identifierInText = regexp.MustCompile(identifierPattern)
)

func identifiersIn(text string) []string {
	return identifierInText.FindAllString(text, -1)
}

// Draft is a local message being composed, kept until it is discarded.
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
	ThreadID    string            `json:"thread_id,omitempty"`
	Attachments []draftAttachment `json:"attachments"`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
}

type draftAttachment struct {
	Name string `json:"name"`
	File string `json:"file"`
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

func (d *Draft) excludedBy(exclusions mailbox.Exclusions) bool {
	return exclusions.Excludes(d.From, d.To, d.Cc, d.Bcc)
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

func (d *Draft) holdsFile(file string) bool {
	return slices.ContainsFunc(d.Attachments, func(item draftAttachment) bool { return item.File == file })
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
	return newLibrary(root, osFiles())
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
		if isDraft && mailbox.ValidMessageID(identifier) {
			ids = append(ids, identifier)
		}
	}
	return ids, nil
}

func (l *library) loadDraft(identifier string) (Draft, error) {
	var draft Draft
	if !mailbox.ValidMessageID(identifier) {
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
	if err := l.removeTree(filepath.Join(l.root, draftFilesDir(identifier))); err != nil {
		return err
	}
	return l.removeFile(draftFile(identifier))
}

type stagedAttachment struct {
	path string
	size int64
}

func (l *library) stageAttachment(identifier string, source io.Reader) (stagedAttachment, error) {
	dir := filepath.Join(l.root, draftFilesDir(identifier))
	if err := os.MkdirAll(dir, storeDirMode); err != nil {
		return stagedAttachment{}, err
	}
	temporary, err := os.CreateTemp(dir, draftCopyPrefix+"*")
	if err != nil {
		return stagedAttachment{}, err
	}
	written, copyErr := io.Copy(temporary, io.LimitReader(source, maxAttachmentBytes+1))
	if copyErr == nil && written > maxAttachmentBytes {
		copyErr = contracts.ErrConnectorTooLarge
	}
	if copyErr != nil {
		return stagedAttachment{}, errors.Join(copyErr, closeAndRemove(temporary))
	}
	if syncErr := temporary.Sync(); syncErr != nil {
		return stagedAttachment{}, errors.Join(syncErr, closeAndRemove(temporary))
	}
	if closeErr := temporary.Close(); closeErr != nil {
		return stagedAttachment{}, errors.Join(closeErr, os.Remove(temporary.Name()))
	}
	return stagedAttachment{path: temporary.Name(), size: written}, nil
}

func (l *library) placeStaged(identifier, staged, file string) error {
	return os.Rename(staged, filepath.Join(l.root, draftFilesDir(identifier), file))
}

func (l *library) removeAttachment(identifier, file string) error {
	return l.removeFile(filepath.Join(draftFilesDir(identifier), file))
}

func (l *library) sweepAttachments(identifier string, draft Draft) {
	dir := filepath.Join(l.root, draftFilesDir(identifier))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if draft.holdsFile(entry.Name()) || isLiveCopy(entry) {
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
	dir := filepath.Join(l.root, draftFilesDir(identifier))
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

const maxAttachmentNameBytes = 255

func attachmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "", name == ".", name == "..", strings.HasPrefix(name, "."):
		return "", ErrBadAttachmentName
	case len(name) > maxAttachmentNameBytes, strings.ContainsAny(name, `/\:`), strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", ErrBadAttachmentName
	}
	return name, nil
}

func checkLine(value string) error {
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ErrHeaderBreak
	}
	return nil
}

func checkAddresses(list string) error {
	if strings.TrimSpace(list) == "" {
		return nil
	}
	if _, err := mail.ParseAddressList(list); err != nil {
		return ErrBadAddress
	}
	return nil
}

func checkReferences(list string) error {
	for _, identifier := range strings.Fields(list) {
		if !messageReference.MatchString(identifier) {
			return ErrBadReference
		}
	}
	return nil
}

func (d *Draft) validate() error {
	fields := []struct {
		name  string
		value string
	}{
		{mimetext.HeaderFrom, d.From},
		{mimetext.HeaderTo, d.To},
		{mimetext.HeaderCc, d.Cc},
		{mimetext.HeaderBcc, d.Bcc},
		{mimetext.HeaderSubject, d.Subject},
	}
	for _, field := range fields {
		if err := checkLine(field.value); err != nil {
			return err
		}
		if len(field.value) > mailbox.MaxFieldBytes {
			return fieldError{field: field.name}
		}
	}
	for _, header := range []string{d.From, d.To, d.Cc, d.Bcc} {
		if err := checkAddresses(header); err != nil {
			return err
		}
	}
	if err := checkReferences(d.InReplyTo); err != nil {
		return err
	}
	if err := checkReferences(d.References); err != nil {
		return err
	}
	if len(d.Body) > maxDraftBody {
		return ErrBodyTooLarge
	}
	return nil
}
