package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const keptName = "kept.json"

type refusedFile struct {
	File

	step    string
	failure error
	open    *int
}

func (f refusedFile) Write(p []byte) (int, error) {
	if f.step == "writing" {
		return 0, f.failure
	}
	return f.File.Write(p)
}

func (f refusedFile) Sync() error {
	if f.step == "flushing" {
		return f.failure
	}
	return f.File.Sync()
}

func (f refusedFile) Close() error {
	*f.open--
	if f.step == "closing" {
		return errors.Join(f.File.Close(), f.failure)
	}
	return f.File.Close()
}

func refusingStep(step string, failure error, open *int) Files {
	files := OSFiles()
	create := files.Create
	files.Create = func(root *os.Root, name string) (File, error) {
		if step == "creating" {
			return nil, failure
		}
		file, err := create(root, name)
		if err != nil {
			return nil, err
		}
		*open++
		return refusedFile{File: file, step: step, failure: failure, open: open}, nil
	}
	if step == "renaming" {
		files.Rename = func(*os.Root, string, string) error { return failure }
	}
	return files
}

func permissionsOf(tb testing.TB, path string) fs.FileMode {
	tb.Helper()
	info, err := os.Stat(path)
	if err != nil {
		tb.Fatal(err)
	}
	return info.Mode().Perm()
}

func storeWithKept(t *testing.T, root string) {
	t.Helper()
	if err := New(root, OSFiles()).WriteJSON(keptName, "previous"); err != nil {
		t.Fatal(err)
	}
}

func readKept(t *testing.T, root string) string {
	t.Helper()
	var kept string
	if _, err := New(root, OSFiles()).ReadJSON(keptName, &kept); err != nil {
		t.Fatal(err)
	}
	return kept
}

func TestAFailureAtAnyStepKeepsThePreviousFileAndLeavesNoTemporary(t *testing.T) {
	failure := errors.New("disk refused the step")
	for _, step := range []string{"creating", "writing", "flushing", "closing", "renaming"} {
		t.Run(step, func(t *testing.T) {
			root := t.TempDir()
			storeWithKept(t, root)
			open := 0
			refusing := New(root, refusingStep(step, failure, &open))
			if err := refusing.WriteJSON(keptName, "next"); !errors.Is(err, failure) {
				t.Fatalf("WriteJSON = %v, want %v", err, failure)
			}
			if got := readKept(t, root); got != "previous" {
				t.Fatalf("file after a failure while %s = %q, want the previous one", step, got)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 {
				t.Fatalf("store holds %d entries (%v), want %s alone", len(entries), err, keptName)
			}
			if open != 0 {
				t.Fatalf("a failure while %s leaves %d files open, want none", step, open)
			}
		})
	}
}

func TestAFailedDirectoryFlushIsReportedWithTheNewFileInPlace(t *testing.T) {
	root := t.TempDir()
	storeWithKept(t, root)
	failure := errors.New("disk refused the directory flush")
	files := OSFiles()
	files.SyncDirectory = func(*os.Root, string) error { return failure }
	if err := New(root, files).WriteJSON(keptName, "next"); !errors.Is(err, failure) {
		t.Fatalf("WriteJSON = %v, want %v", err, failure)
	}
	if got := readKept(t, root); got != "next" {
		t.Fatalf("file after a failed directory flush = %q, want the new one", got)
	}
}

func TestAWriteThroughALinkOutsideTheStoreIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	t.Run("a message", func(t *testing.T) {
		refusesWriteThroughLink(t, messagesDir, func(store *Store) error {
			return store.Put(mailbox.Message{ID: "victim"})
		})
	})
	t.Run("an attachment", func(t *testing.T) {
		refusesWriteThroughLink(t, draftsDir, func(store *Store) error {
			_, err := store.StageAttachment(draftTestID, strings.NewReader("notes"))
			return err
		})
	})
}

func refusesWriteThroughLink(t *testing.T, link string, write func(*Store) error) {
	t.Helper()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.json")
	if err := os.WriteFile(victim, []byte("keep"), fileMode); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, link)); err != nil {
		t.Fatal(err)
	}
	if err := write(New(root, OSFiles())); err == nil {
		t.Fatal("the write through a link outside the store succeeded")
	}
	if kept, err := os.ReadFile(victim); err != nil || string(kept) != "keep" {
		t.Fatalf("the file outside the store holds %q (%v), want it untouched", kept, err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the folder outside the store holds %d entries (%v), want the victim alone", len(entries), err)
	}
}

func TestARemovalThroughALinkOutsideTheStoreIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.json")
	if err := os.WriteFile(victim, []byte("keep"), fileMode); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, messagesDir)); err != nil {
		t.Fatal(err)
	}
	if err := New(root, OSFiles()).RemoveFile(filepath.Join(messagesDir, "victim.json")); err == nil {
		t.Fatal("the removal through a link outside the store succeeded")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("the file outside the store was removed: %v", err)
	}
}

func TestAReadThroughALinkOutsideTheStoreIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	reads := []struct {
		name string
		link string
		read func(*Store) error
	}{
		{name: "an attachment", link: draftFilesDir(draftTestID), read: func(store *Store) error {
			_, err := store.ReadAttachments(draftTestID, []mailbox.DraftAttachment{{Name: "secret.txt", File: "secret.txt"}})
			return err
		}},
		{name: "the drafts", link: draftsDir, read: func(store *Store) error {
			_, err := store.DraftIDs()
			return err
		}},
		{name: "a draft", link: draftsDir, read: func(store *Store) error {
			_, err := store.HasDraft(draftTestID)
			return err
		}},
		{name: "the outbox", link: outboxDir, read: func(store *Store) error {
			_, err := store.OutgoingIDs()
			return err
		}},
		{name: "the messages", link: messagesDir, read: func(store *Store) error {
			_, err := Open(store.Root(), OSFiles())
			return err
		}},
	}
	for _, tc := range reads {
		t.Run(tc.name, func(t *testing.T) {
			outside, root := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), fileMode); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, tc.link)
			if err := os.MkdirAll(filepath.Dir(link), dirMode); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			if err := tc.read(New(root, OSFiles())); err == nil {
				t.Fatal("the read through a link outside the store succeeded")
			}
		})
	}
}

func TestAMessageReplacedByALinkOutsideTheStoreIsNotTrustedFromTheIndex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	root := t.TempDir()
	putStoredMessage(t, root, "first")
	stored, outside := filepath.Join(root, messagesDir, "a1.json"), filepath.Join(t.TempDir(), "a1.json")
	if err := os.Rename(stored, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, OSFiles()); err == nil {
		t.Fatal("the index vouched for a message behind a link outside the store")
	}
}

func TestAWriteTightensAWiderStateFolderAndItsSubfolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not keep Unix permissions")
	}
	root := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(filepath.Join(root, messagesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, messagesDir)} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := New(root, OSFiles()).Put(mailbox.Message{ID: "a1"}); err != nil {
		t.Fatal(err)
	}
	if got := permissionsOf(t, root); got != dirMode {
		t.Fatalf("state folder mode = %o, want %o", got, dirMode)
	}
	if got := permissionsOf(t, filepath.Join(root, messagesDir)); got != dirMode {
		t.Fatalf("messages folder mode = %o, want %o", got, dirMode)
	}
	if got := permissionsOf(t, filepath.Join(root, messagesDir, "a1.json")); got != fileMode {
		t.Fatalf("message file mode = %o, want %o", got, fileMode)
	}
}

func TestAReadCreatesNorTightensAnything(t *testing.T) {
	t.Run("an absent store", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "state")
		readEverything(t, root)
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a read created the store: %v", err)
		}
	})
	t.Run("a wider folder", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows does not keep Unix permissions")
		}
		root := t.TempDir()
		if err := os.Chmod(root, 0o755); err != nil {
			t.Fatal(err)
		}
		readEverything(t, root)
		if got := permissionsOf(t, root); got != 0o755 {
			t.Fatalf("a read tightened the store to %o, want 755 kept", got)
		}
	})
}

func readEverything(t *testing.T, root string) {
	t.Helper()
	store := New(root, OSFiles())
	if _, err := store.Labels(); err != nil {
		t.Fatalf("Labels = %v", err)
	}
	if _, err := store.Rules(); err != nil {
		t.Fatalf("Rules = %v", err)
	}
	if _, err := store.Snoozes(); err != nil {
		t.Fatalf("Snoozes = %v", err)
	}
	if _, err := store.Followups(); err != nil {
		t.Fatalf("Followups = %v", err)
	}
	if _, err := store.Notices(); err != nil {
		t.Fatalf("Notices = %v", err)
	}
	if _, err := store.Horizon(); err != nil {
		t.Fatalf("Horizon = %v", err)
	}
}

func TestAnAttachmentCopyThatFailsAtItsCloseLeavesNoCopy(t *testing.T) {
	root := t.TempDir()
	failure := errors.New("disk refused the close")
	_, err := New(root, refusingStep("closing", failure, new(int))).StageAttachment(draftTestID, strings.NewReader("notes"))
	if !errors.Is(err, failure) {
		t.Fatalf("StageAttachment = %v, want %v", err, failure)
	}
	entries, readErr := os.ReadDir(filepath.Join(root, draftFilesDir(draftTestID)))
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("the attachments folder holds %d entries (%v), want none", len(entries), readErr)
	}
}
