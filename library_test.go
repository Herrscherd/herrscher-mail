package mail

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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
		if _, err := lib.get(id); !errors.Is(err, mailbox.ErrAbsent) {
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
	for _, message := range lib.list() {
		kept = append(kept, message.ID)
	}
	if len(kept) != 2 || kept[0] != "4" || kept[1] != "1" {
		t.Fatalf("kept %v, want the newest 4 and the starred 1", kept)
	}
	if _, err := os.Stat(filepath.Join(lib.root, messagesDir, "2.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the evicted message file is still there: %v", err)
	}
}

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

func putTwoStoredMessages(t *testing.T, root string) {
	t.Helper()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "b2"} {
		if err := lib.put(mailbox.Message{ID: id, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lib.flush(); err != nil {
		t.Fatal(err)
	}
}

func reopenedCount(t *testing.T, root string) int {
	t.Helper()
	reopened, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	return len(reopened.list())
}

func indexDamages() map[string]func(t *testing.T, root string) {
	return map[string]func(t *testing.T, root string){
		"missing": func(t *testing.T, root string) {
			t.Helper()
			if err := os.Remove(filepath.Join(root, indexFile)); err != nil {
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
		if err := os.WriteFile(filepath.Join(root, indexFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
