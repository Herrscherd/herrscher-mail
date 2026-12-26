package mail

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	storedMessagesDir = "messages"
	storedHorizonFile = "rules_horizon.json"
)

func TestTheLibraryRefusesIdentifiersThatAreNotMessageIDs(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../labels", "a/b", "", "a.b", "..", "x y"} {
		if err := lib.Put(mailbox.Message{ID: id}); !errors.Is(err, ErrNoMessage) {
			t.Errorf("put(%q) = %v, want ErrNoMessage", id, err)
		}
		if _, err := lib.Get(id); !errors.Is(err, ErrNoMessage) {
			t.Errorf("get(%q) = %v, want ErrNoMessage", id, err)
		}
	}
	if err := lib.Put(mailbox.Message{ID: "abc-DEF_9"}); err != nil {
		t.Fatalf("a non hexadecimal Gmail-style identifier is refused: %v", err)
	}
}

func TestEvictionDropsTheOldestUnstarredMessagesFirst(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index, id := range []string{"1", "2", "3", "4"} {
		message := mailbox.Message{ID: id, Date: base.Add(time.Duration(index) * time.Hour), Starred: id == "1"}
		if err := lib.Put(message); err != nil {
			t.Fatal(err)
		}
	}
	if err := lib.evict(2, nil); err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, message := range lib.List() {
		kept = append(kept, message.ID)
	}
	if len(kept) != 2 || kept[0] != "4" || kept[1] != "1" {
		t.Fatalf("kept %v, want the newest 4 and the starred 1", kept)
	}
	if _, err := os.Stat(filepath.Join(lib.Root(), storedMessagesDir, "2.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the evicted message file is still there: %v", err)
	}
}

func snoozedAt(t *testing.T, lib *library) bool {
	t.Helper()
	dates, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	_, waiting := dates["m1"]
	return waiting
}

func snoozedLibrary(t *testing.T, labels ...string) *library {
	t.Helper()
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Put(mailbox.Message{ID: "m1", LabelIDs: labels}); err != nil {
		t.Fatal(err)
	}
	if err := lib.SaveSnoozes(mailbox.Snoozes{"m1": time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	return lib
}

func TestPuttingAMessageBackInTheInboxForgetsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.Put(mailbox.Message{ID: "m1", LabelIDs: []string{mailbox.InboxLabel}}); err != nil {
		t.Fatal(err)
	}
	if snoozedAt(t, lib) {
		t.Fatal("a message back in the inbox still waits for its snooze")
	}
}

func TestPuttingAMessageOutsideTheInboxKeepsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.Put(mailbox.Message{ID: "m1", LabelIDs: []string{"SENT"}}); err != nil {
		t.Fatal(err)
	}
	if !snoozedAt(t, lib) {
		t.Fatal("a put outside the inbox forgot the snooze")
	}
}

func TestRemovingAMessageForgetsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.Remove("m1"); err != nil {
		t.Fatal(err)
	}
	if snoozedAt(t, lib) {
		t.Fatal("a removed message still waits for its snooze")
	}
}

func TestDiscardingAMessageKeepsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.Discard("m1"); err != nil {
		t.Fatal(err)
	}
	if !snoozedAt(t, lib) {
		t.Fatal("a discarded message no longer waits for its snooze")
	}
}

func TestEvictionRaisesTheHorizonBeforeDroppingAnyMessage(t *testing.T) {
	root := t.TempDir()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index, id := range []string{"1", "2", "3"} {
		if err = lib.Put(mailbox.Message{ID: id, Date: base.Add(time.Duration(index) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	files := disk.OSFiles()
	files.Rename = func(*os.Root, string, string) error { return os.ErrPermission }
	refused, err := openLibraryWith(root, files)
	if err != nil {
		t.Fatal(err)
	}
	if err := refused.evict(1, nil); err == nil {
		t.Fatal("an eviction whose horizon cannot be saved succeeded")
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, err := os.Stat(filepath.Join(root, storedMessagesDir, id+".json")); err != nil {
			t.Fatalf("message %s was dropped before its horizon was saved: %v", id, err)
		}
	}
}

func TestAnUnreadableSnoozesFileIsNeverReplacedByAnEmptyOne(t *testing.T) {
	root := t.TempDir()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "snoozes.json")
	corrupt := []byte("{not json")
	if err = os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	err = lib.withSnoozes(func(dates mailbox.Snoozes) { dates["1"] = time.Now() })
	if !errors.Is(err, ErrSnoozesUnreadable) {
		t.Fatalf("withSnoozes on a corrupt file = %v, want ErrSnoozesUnreadable", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, corrupt) {
		t.Fatalf("the unreadable snoozes file was rewritten as %q", after)
	}
}
