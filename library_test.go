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
