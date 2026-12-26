package disk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheIndexIsRebuiltFromTheFilesWhenMissingStaleOrUnreadable(t *testing.T) {
	root := t.TempDir()
	putTwoStoredMessages(t, root)
	for name, damage := range indexDamages() {
		t.Run(name, func(t *testing.T) {
			damage(t, root)
			if got := reopenedCount(t, root); got != 2 {
				t.Fatalf("reopened library lists %d messages, want 2 rebuilt from the files", got)
			}
		})
	}
}

func TestTheIndexIsNotKeptWhenAMessageFileChanged(t *testing.T) {
	changes := []struct {
		name     string
		subject  string
		keepTime bool
	}{
		{name: "size", subject: "a longer subject", keepTime: true},
		{name: "modified", subject: "other", keepTime: false},
	}
	for _, change := range changes {
		t.Run(change.name, func(t *testing.T) {
			checkIndexFollowsChangedFile(t, change.subject, change.keepTime)
		})
	}
}

func checkIndexFollowsChangedFile(t *testing.T, subject string, keepTime bool) {
	t.Helper()
	root := t.TempDir()
	putStoredMessage(t, root, "first")
	path := filepath.Join(root, messagesDir, "a1.json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	rewriteSubject(t, path, "first", subject)
	moment := before.ModTime()
	if !keepTime {
		moment = moment.Add(time.Hour)
	}
	if err = os.Chtimes(path, moment, moment); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	indexed, known := reopened.Indexed("a1")
	if !known || indexed.Subject != subject {
		t.Fatalf("reopened index holds subject %q, want %q rebuilt from the file", indexed.Subject, subject)
	}
}

func TestAnUnreadableMessageIsReportedAndItsFileKept(t *testing.T) {
	root := t.TempDir()
	putStoredMessage(t, root, "first")
	path := filepath.Join(root, messagesDir, "a1.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Unreadable(); !slices.Equal(got, []string{"a1"}) {
		t.Fatalf("unreadable messages = %v, want a1", got)
	}
	_, err = reopened.Get("a1")
	if unreadable, ok := errors.AsType[*mailbox.UnreadableError](err); !ok || unreadable.ID != "a1" {
		t.Fatalf("Get = %v, want a1 reported unreadable", err)
	}
	if kept, readErr := os.ReadFile(path); readErr != nil || string(kept) != "{not json" {
		t.Fatalf("the unreadable file holds %q (%v), want it untouched", kept, readErr)
	}
}

func TestAFailedReplacementKeepsThePreviousMessage(t *testing.T) {
	root := t.TempDir()
	putStoredMessage(t, root, "first")
	refused := errors.New("rename refused")
	files := OSFiles()
	files.Rename = func(*os.Root, string, string) error { return refused }
	lib, err := Open(root, files)
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "a1", Subject: "second"}); !errors.Is(err, refused) {
		t.Fatalf("Put = %v, want the refused rename", err)
	}
	kept, err := lib.Get("a1")
	if err != nil || kept.Subject != "first" {
		t.Fatalf("the message holds subject %q (%v), want first", kept.Subject, err)
	}
	left, err := os.ReadDir(filepath.Join(root, messagesDir))
	if err != nil || len(left) != 1 {
		t.Fatalf("the directory holds %d files (%v), want the message alone", len(left), err)
	}
}

func putStoredMessage(t *testing.T, root, subject string) {
	t.Helper()
	lib, err := Open(root, OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Put(mailbox.Message{ID: "a1", Subject: subject, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if err := lib.Flush(); err != nil {
		t.Fatal(err)
	}
}

func rewriteSubject(t *testing.T, path, from, to string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	needle := []byte(`"subject":"` + from + `"`)
	if !bytes.Contains(content, needle) {
		t.Fatalf("message file has no %s subject to rewrite", needle)
	}
	updated := bytes.Replace(content, needle, []byte(`"subject":"`+to+`"`), 1)
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatal(err)
	}
}

func putTwoStoredMessages(t *testing.T, root string) {
	t.Helper()
	lib, err := Open(root, OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "b2"} {
		if err := lib.Put(mailbox.Message{ID: id, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lib.Flush(); err != nil {
		t.Fatal(err)
	}
}

func reopenedCount(t *testing.T, root string) int {
	t.Helper()
	reopened, err := Open(root, OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	return len(reopened.List())
}

func indexDamages() map[string]func(t *testing.T, root string) {
	return map[string]func(t *testing.T, root string){
		"missing": func(t *testing.T, root string) {
			t.Helper()
			if err := os.Remove(filepath.Join(root, IndexFile)); err != nil {
				t.Fatal(err)
			}
		},
		"stale":      writeIndex(`[{"id":"a1"}]`),
		"unreadable": writeIndex(`{not json`),
	}
}

func writeIndex(content string) func(t *testing.T, root string) {
	return func(t *testing.T, root string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, IndexFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
