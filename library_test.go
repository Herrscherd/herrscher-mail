package mail

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheLibraryRefusesIdentifiersThatAreNotMessageIDs(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../labels", "a/b", "", "a.b", "..", "x y"} {
		if err := lib.put(mailbox.Message{ID: id}); !errors.Is(err, mailbox.ErrAbsent) {
			t.Errorf("put(%q) = %v, want ErrNoMessage", id, err)
		}
		if _, err := lib.Get(id); !errors.Is(err, mailbox.ErrAbsent) {
			t.Errorf("get(%q) = %v, want ErrNoMessage", id, err)
		}
	}
	if err := lib.put(mailbox.Message{ID: "abc-DEF_9"}); err != nil {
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
		if err := lib.put(message); err != nil {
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
	if _, err := os.Stat(filepath.Join(lib.Root(), disk.MessagesDir, "2.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the evicted message file is still there: %v", err)
	}
}

func snoozedAt(t *testing.T, lib *library) bool {
	t.Helper()
	dates, err := lib.snoozeDates()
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
	if err := lib.put(mailbox.Message{ID: "m1", LabelIDs: labels}); err != nil {
		t.Fatal(err)
	}
	if err := lib.saveSnoozes(map[string]time.Time{"m1": time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	return lib
}

func TestPuttingAMessageBackInTheInboxForgetsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.put(mailbox.Message{ID: "m1", LabelIDs: []string{gmailInbox}}); err != nil {
		t.Fatal(err)
	}
	if snoozedAt(t, lib) {
		t.Fatal("a message back in the inbox still waits for its snooze")
	}
}

func TestPuttingAMessageOutsideTheInboxKeepsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.put(mailbox.Message{ID: "m1", LabelIDs: []string{"SENT"}}); err != nil {
		t.Fatal(err)
	}
	if !snoozedAt(t, lib) {
		t.Fatal("a put outside the inbox forgot the snooze")
	}
}

func TestRemovingAMessageForgetsItsSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.remove("m1"); err != nil {
		t.Fatal(err)
	}
	if snoozedAt(t, lib) {
		t.Fatal("a removed message still waits for its snooze")
	}
}

func TestTheStoreRemovalAloneKeepsTheSnooze(t *testing.T) {
	lib := snoozedLibrary(t, "SENT")
	if err := lib.Remove("m1"); err != nil {
		t.Fatal(err)
	}
	if !snoozedAt(t, lib) {
		t.Fatal("the persistence removal forgot the snooze, the report effect leaked into the store")
	}
}
