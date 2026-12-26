package disk

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	draftsDir        = "drafts"
	draftFilesSuffix = ".files"
	draftCopyPrefix  = ".copy-"
	staleCopyAge     = time.Hour
)

// AttachmentTooLargeError reports an attachment stream longer than a draft attachment may be, and what kept its copy from being removed.
type AttachmentTooLargeError struct {
	Cleanup error
}

// Error describes the oversized attachment in English.
func (e *AttachmentTooLargeError) Error() string {
	return "the attachment is larger than a draft attachment may be"
}

// Unwrap returns the failure met while discarding the copy, nil when there was none.
func (e *AttachmentTooLargeError) Unwrap() error {
	return e.Cleanup
}

// StagedAttachment is an attachment copied beside its draft, not yet placed under its final name.
type StagedAttachment struct {
	Path string
	Size int64
}

func draftFile(identifier string) string {
	return filepath.Join(draftsDir, identifier+".json")
}

func draftFilesDir(identifier string) string {
	return filepath.Join(draftsDir, identifier+draftFilesSuffix)
}

// DraftIDs lists the drafts whose file name is a valid identifier: an absent folder holds none.
func (s *Store) DraftIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, draftsDir))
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

// Draft reads a draft: an absent one, or an invalid identifier, is mailbox.ErrAbsent, and a corrupt one is an *mailbox.UnreadableError.
func (s *Store) Draft(identifier string) (mailbox.Draft, error) {
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Draft{}, mailbox.ErrAbsent
	}
	var draft mailbox.Draft
	found, err := s.ReadJSON(draftFile(identifier), &draft)
	if errors.Is(err, ErrCorrupt) {
		return mailbox.Draft{}, &mailbox.UnreadableError{ID: identifier}
	}
	if errors.Is(err, os.ErrNotExist) || (err == nil && !found) {
		return mailbox.Draft{}, mailbox.ErrAbsent
	}
	if err != nil {
		return mailbox.Draft{}, err
	}
	return draft, nil
}

// HasDraft reports whether a file exists under the identifier of a draft, whatever its content.
func (s *Store) HasDraft(identifier string) (bool, error) {
	if !mailbox.ValidMessageID(identifier) {
		return false, nil
	}
	return s.fileExists(draftFile(identifier))
}

// SaveDraft replaces the file of a draft, and creates the drafts folder when it is missing.
func (s *Store) SaveDraft(draft mailbox.Draft) error {
	if !mailbox.ValidMessageID(draft.ID) {
		return mailbox.ErrAbsent
	}
	if err := os.MkdirAll(filepath.Join(s.root, draftsDir), dirMode); err != nil {
		return err
	}
	return s.WriteJSON(draftFile(draft.ID), draft)
}

// RemoveDraft deletes the file of a draft and keeps its attachments.
func (s *Store) RemoveDraft(identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	return s.RemoveFile(draftFile(identifier))
}

// DiscardDraft deletes a draft with its attachments, and nothing when the identifier is invalid.
func (s *Store) DiscardDraft(identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	if err := s.removeTree(filepath.Join(s.root, draftFilesDir(identifier))); err != nil {
		return err
	}
	return s.RemoveDraft(identifier)
}

// StageAttachment copies an attachment stream beside its draft, and refuses a stream longer than an attachment may be.
func (s *Store) StageAttachment(identifier string, source io.Reader) (StagedAttachment, error) {
	if !mailbox.ValidMessageID(identifier) {
		return StagedAttachment{}, mailbox.ErrAbsent
	}
	dir := filepath.Join(s.root, draftFilesDir(identifier))
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return StagedAttachment{}, err
	}
	temporary, err := os.CreateTemp(dir, draftCopyPrefix+"*")
	if err != nil {
		return StagedAttachment{}, err
	}
	written, copyErr := io.Copy(temporary, io.LimitReader(source, mailbox.MaxAttachmentBytes+1))
	if copyErr != nil {
		return StagedAttachment{}, errors.Join(copyErr, s.closeAndRemove(temporary))
	}
	if written > mailbox.MaxAttachmentBytes {
		return StagedAttachment{}, &AttachmentTooLargeError{Cleanup: s.closeAndRemove(temporary)}
	}
	if syncErr := temporary.Sync(); syncErr != nil {
		return StagedAttachment{}, errors.Join(syncErr, s.closeAndRemove(temporary))
	}
	if closeErr := temporary.Close(); closeErr != nil {
		return StagedAttachment{}, errors.Join(closeErr, s.files.Remove(temporary.Name()))
	}
	return StagedAttachment{Path: temporary.Name(), Size: written}, nil
}

// PlaceStaged moves a staged attachment under its final file name in the folder of its draft.
func (s *Store) PlaceStaged(identifier string, staged StagedAttachment, file string) error {
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.ErrAbsent
	}
	return os.Rename(staged.Path, filepath.Join(s.root, draftFilesDir(identifier), file))
}

// RemoveAttachment deletes one attached file of a draft.
func (s *Store) RemoveAttachment(identifier, file string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	return s.RemoveFile(filepath.Join(draftFilesDir(identifier), file))
}

// AbandonStaged deletes a staged attachment that was never placed, and the folder of its draft when that leaves it empty.
func (s *Store) AbandonStaged(identifier string, staged StagedAttachment) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	return errors.Join(removeIfPresent(staged.Path), s.removeFilesDirIfEmpty(identifier))
}

// SweepAttachments deletes the attached files that the draft no longer holds, except the copies still being written.
func (s *Store) SweepAttachments(identifier string, draft mailbox.Draft) {
	if !mailbox.ValidMessageID(identifier) {
		return
	}
	dir := filepath.Join(s.root, draftFilesDir(identifier))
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

// ReadAttachments reads the attached files of a draft in the order of its attachments, from inside its folder only.
func (s *Store) ReadAttachments(identifier string, attachments []mailbox.DraftAttachment) ([]mimetext.File, error) {
	files := make([]mimetext.File, 0, len(attachments))
	if len(attachments) == 0 {
		return files, nil
	}
	if !mailbox.ValidMessageID(identifier) {
		return nil, mailbox.ErrAbsent
	}
	root, err := os.OpenRoot(filepath.Join(s.root, draftFilesDir(identifier)))
	if err != nil {
		return nil, err
	}
	for _, item := range attachments {
		data, err := root.ReadFile(item.File)
		if err != nil {
			return nil, errors.Join(err, root.Close())
		}
		files = append(files, mimetext.File{Name: item.Name, Data: data})
	}
	return files, root.Close()
}

func isLiveCopy(entry os.DirEntry) bool {
	if !strings.HasPrefix(entry.Name(), draftCopyPrefix) {
		return false
	}
	info, err := entry.Info()
	return err == nil && time.Since(info.ModTime()) < staleCopyAge
}

func (s *Store) removeFilesDirIfEmpty(identifier string) error {
	dir := filepath.Join(s.root, draftFilesDir(identifier))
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
