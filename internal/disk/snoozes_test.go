package disk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestAnAbsentSnoozesFileHoldsNoMessage(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	snoozes, err := store.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	if len(snoozes) != 0 {
		t.Fatalf("snoozes %v from an absent file, want none", snoozes)
	}
}

func TestAnUnreadableSnoozesFileIsReportedAndKeptAsItIs(t *testing.T) {
	root := t.TempDir()
	garbage := []byte("{not json")
	if err := os.WriteFile(filepath.Join(root, snoozesFile), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(root, OSFiles())
	snoozes, err := store.Snoozes()
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("reading an unreadable snoozes file = %v, want ErrCorrupt", err)
	}
	if snoozes != nil {
		t.Fatalf("snoozes %v from an unreadable file, want none", snoozes)
	}
	kept, readErr := os.ReadFile(filepath.Join(root, snoozesFile))
	if readErr != nil || !bytes.Equal(kept, garbage) {
		t.Fatalf("the unreadable snoozes file changed to %q (%v)", kept, readErr)
	}
}

func TestSavedSnoozesKeepTheirFileFormat(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	until := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	if err := store.SaveSnoozes(mailbox.Snoozes{"b": until, "a": until}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, snoozesFile))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"a","until":"2027-01-15T09:00:00Z"},{"id":"b","until":"2027-01-15T09:00:00Z"}]`
	if string(raw) != want {
		t.Fatalf("file %s, want %s", raw, want)
	}
}

func TestSnoozesReadBackWhatWasSaved(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	until := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	if err := store.SaveSnoozes(mailbox.Snoozes{"m1": until}); err != nil {
		t.Fatal(err)
	}
	snoozes, err := store.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := snoozes["m1"]; !ok || !got.Equal(until) || len(snoozes) != 1 {
		t.Fatalf("snoozes %v read back, want m1 until %v", snoozes, until)
	}
}

func TestEmptySnoozesRemoveTheirFile(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	if err := store.SaveSnoozes(mailbox.Snoozes{"m1": time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSnoozes(mailbox.Snoozes{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, snoozesFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the snoozes file of no waiting message is still there: %v", err)
	}
}
