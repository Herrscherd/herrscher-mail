package disk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const draftTestID = "0123abcd"

func TestAnInvalidIdentifierOpensAndRemovesNothing(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim.json")
	if err := os.WriteFile(victim, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	victimFiles := filepath.Join(root, "victim.files")
	if err := os.MkdirAll(victimFiles, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victimFiles, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(root, OSFiles())
	const identifier = "../victim"
	if _, err := store.Draft(identifier); !errors.Is(err, mailbox.ErrAbsent) {
		t.Errorf("Draft(invalid) = %v, want ErrAbsent", err)
	}
	if err := store.DiscardDraft(identifier); err != nil {
		t.Errorf("DiscardDraft(invalid) = %v, want nil", err)
	}
	if err := store.RemoveDraft(identifier); err != nil {
		t.Errorf("RemoveDraft(invalid) = %v, want nil", err)
	}
	if _, err := store.StageAttachment(identifier, strings.NewReader("notes")); !errors.Is(err, mailbox.ErrAbsent) {
		t.Errorf("StageAttachment(invalid) = %v, want ErrAbsent", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("the file outside the drafts was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(victimFiles, "keep.txt")); err != nil {
		t.Errorf("the attachments folder outside the drafts was removed: %v", err)
	}
}

func TestAnAbsentFolderHoldsNoDraftAndNoAttachment(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "missing"), OSFiles())
	ids, err := store.DraftIDs()
	if err != nil || len(ids) != 0 {
		t.Errorf("DraftIDs() = %v, %v, want none and no error", ids, err)
	}
	if _, err := store.Draft(draftTestID); !errors.Is(err, mailbox.ErrAbsent) {
		t.Errorf("Draft(absent) = %v, want ErrAbsent", err)
	}
	if err := store.DiscardDraft(draftTestID); err != nil {
		t.Errorf("DiscardDraft(absent) = %v, want nil", err)
	}
}

func TestAnAttachmentNameCannotLeaveItsDraftFolder(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, draftFilesDir(draftTestID)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, draftsDir, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(root, OSFiles())
	attachments := []mailbox.DraftAttachment{{Name: "notes.txt", File: "../secret.txt", Size: 6}}
	if _, err := store.ReadAttachments(draftTestID, attachments); err == nil {
		t.Error("ReadAttachments read a file outside the draft folder")
	}
}

func TestACopyThatCannotBePlacedOrRemovedReportsTheFailure(t *testing.T) {
	placeErr, removeErr := errors.New("the folder refuses the new name"), errors.New("the copy is held open")
	files := OSFiles()
	files.Rename = func(*os.Root, string, string) error { return placeErr }
	files.Remove = func(*os.Root, string) error { return removeErr }
	store := New(t.TempDir(), files)
	staged, err := store.StageAttachment(draftTestID, strings.NewReader("notes"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PlaceStaged(draftTestID, staged, "f0"); !errors.Is(err, placeErr) {
		t.Errorf("PlaceStaged = %v, want the failed rename", err)
	}
	if err := store.AbandonStaged(draftTestID, staged); !errors.Is(err, removeErr) {
		t.Errorf("AbandonStaged = %v, want the failed removal", err)
	}
}

func TestAnAbandonedCopyAlreadyGoneIsNotAnError(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	staged, err := store.StageAttachment(draftTestID, strings.NewReader("notes"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.AbandonStaged(draftTestID, staged); err != nil {
			t.Fatalf("AbandonStaged = %v, want nil", err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, filepath.Dir(staged.Path))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the emptied attachments folder is still there: %v", err)
	}
}
