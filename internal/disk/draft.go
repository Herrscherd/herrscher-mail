package disk

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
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

// StagedAttachment is an attachment copied beside its draft, not yet placed under its final name. Path is relative to the root of the store.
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
	entries, err := s.listDir(draftsDir)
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
	return s.withRootIfPresent(func(root *os.Root) error {
		if err := s.files.RemoveTree(root, draftFilesDir(identifier)); err != nil {
			return err
		}
		return s.removeIfPresent(root, draftFile(identifier))
	})
}

// StageAttachment copies an attachment stream beside its draft, and refuses a stream longer than an attachment may be.
func (s *Store) StageAttachment(identifier string, source io.Reader) (StagedAttachment, error) {
	if !mailbox.ValidMessageID(identifier) {
		return StagedAttachment{}, mailbox.ErrAbsent
	}
	dir := draftFilesDir(identifier)
	var staged StagedAttachment
	err := s.withDir(dir, func(root *os.Root) error {
		name := filepath.Join(dir, draftCopyPrefix+rand.Text())
		written, copyErr := s.copyTo(root, name, source)
		staged = StagedAttachment{Path: name, Size: written}
		return copyErr
	})
	if err != nil {
		return StagedAttachment{}, err
	}
	return staged, nil
}

func (s *Store) copyTo(root *os.Root, name string, source io.Reader) (int64, error) {
	file, err := s.files.Create(root, name)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(file, io.LimitReader(source, mailbox.MaxAttachmentBytes+1))
	if copyErr != nil {
		return 0, errors.Join(copyErr, s.discardCopy(root, name, file))
	}
	if written > mailbox.MaxAttachmentBytes {
		return 0, &AttachmentTooLargeError{Cleanup: s.discardCopy(root, name, file)}
	}
	if err := file.Sync(); err != nil {
		return 0, errors.Join(err, s.discardCopy(root, name, file))
	}
	if err := file.Close(); err != nil {
		return 0, errors.Join(err, s.removeIfPresent(root, name))
	}
	return written, nil
}

func (s *Store) discardCopy(root *os.Root, name string, file File) error {
	return errors.Join(file.Close(), s.removeIfPresent(root, name))
}

// PlaceStaged moves a staged attachment under its final file name in the folder of its draft.
func (s *Store) PlaceStaged(identifier string, staged StagedAttachment, file string) error {
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.ErrAbsent
	}
	return s.withRoot(func(root *os.Root) error {
		return s.files.Rename(root, staged.Path, filepath.Join(draftFilesDir(identifier), file))
	})
}

// RemoveAttachment deletes one attached file of a draft.
func (s *Store) RemoveAttachment(identifier, file string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	return s.withRootIfPresent(func(root *os.Root) error {
		return s.removeIfPresent(root, filepath.Join(draftFilesDir(identifier), file))
	})
}

// AbandonStaged deletes a staged attachment that was never placed, and the folder of its draft when that leaves it empty.
func (s *Store) AbandonStaged(identifier string, staged StagedAttachment) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	return s.withRootIfPresent(func(root *os.Root) error {
		return errors.Join(s.removeIfPresent(root, staged.Path), s.removeFilesDirIfEmpty(root, identifier))
	})
}

// SweepAttachments deletes the attached files that the draft no longer holds, except the copies still being written. A file that cannot be deleted waits for the next sweep.
func (s *Store) SweepAttachments(identifier string, draft mailbox.Draft) {
	if !mailbox.ValidMessageID(identifier) {
		return
	}
	if err := s.withRootIfPresent(func(root *os.Root) error {
		return s.sweepDir(root, draftFilesDir(identifier), draft)
	}); err != nil {
		return
	}
}

func (s *Store) sweepDir(root *os.Root, dir string, draft mailbox.Draft) error {
	entries, failure := entriesOf(root, dir)
	for _, entry := range entries {
		if draft.HoldsFile(entry.Name()) || isLiveCopy(entry) {
			continue
		}
		failure = errors.Join(failure, s.removeIfPresent(root, filepath.Join(dir, entry.Name())))
	}
	return failure
}

// ReadAttachments reads the attached files of a draft in the order of its attachments, from inside its folder only.
func (s *Store) ReadAttachments(identifier string, attachments []mailbox.DraftAttachment) ([]mimetext.File, error) {
	if len(attachments) == 0 {
		return []mimetext.File{}, nil
	}
	if !mailbox.ValidMessageID(identifier) {
		return nil, mailbox.ErrAbsent
	}
	var files []mimetext.File
	err := s.withRoot(func(root *os.Root) error {
		folder, err := root.OpenRoot(draftFilesDir(identifier))
		if err != nil {
			return err
		}
		files, err = readAttached(folder, attachments)
		return errors.Join(err, folder.Close())
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func readAttached(folder *os.Root, attachments []mailbox.DraftAttachment) ([]mimetext.File, error) {
	files := make([]mimetext.File, 0, len(attachments))
	for _, item := range attachments {
		data, err := folder.ReadFile(item.File)
		if err != nil {
			return nil, err
		}
		files = append(files, mimetext.File{Name: item.Name, Data: data})
	}
	return files, nil
}

func isLiveCopy(entry fs.DirEntry) bool {
	if !strings.HasPrefix(entry.Name(), draftCopyPrefix) {
		return false
	}
	info, err := entry.Info()
	return err == nil && time.Since(info.ModTime()) < staleCopyAge
}

func (s *Store) removeFilesDirIfEmpty(root *os.Root, identifier string) error {
	dir := draftFilesDir(identifier)
	entries, err := entriesOf(root, dir)
	if err != nil || len(entries) > 0 {
		return err
	}
	return s.removeIfPresent(root, dir)
}
