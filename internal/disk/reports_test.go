package disk

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestAnAbsentReportsFileHoldsNoMessage(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	reports, err := store.Reports()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 0 {
		t.Fatalf("reports %v from an absent file, want none", reports)
	}
}

func TestAnUnreadableReportsFileIsReportedAndKeptAsItIs(t *testing.T) {
	root := t.TempDir()
	garbage := []byte("{not json")
	if err := os.WriteFile(filepath.Join(root, ReportsFile), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(root, OSFiles())
	reports, err := store.Reports()
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("reading an unreadable reports file = %v, want ErrCorrupt", err)
	}
	if reports != nil {
		t.Fatalf("reports %v from an unreadable file, want none", reports)
	}
	kept, readErr := os.ReadFile(filepath.Join(root, ReportsFile))
	if readErr != nil || string(kept) != string(garbage) {
		t.Fatalf("the unreadable reports file changed to %q (%v)", kept, readErr)
	}
}

func TestSavedReportsKeepTheirFileFormat(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	until := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	if err := store.SaveReports(mailbox.Reports{"b": until, "a": until}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ReportsFile))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"a","until":"2027-01-15T09:00:00Z"},{"id":"b","until":"2027-01-15T09:00:00Z"}]`
	if string(raw) != want {
		t.Fatalf("file %s, want %s", raw, want)
	}
}

func TestReportsReadBackWhatWasSaved(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	until := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	if err := store.SaveReports(mailbox.Reports{"m1": until}); err != nil {
		t.Fatal(err)
	}
	reports, err := store.Reports()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reports["m1"]; !ok || !got.Equal(until) || len(reports) != 1 {
		t.Fatalf("reports %v read back, want m1 until %v", reports, until)
	}
}

func TestEmptyReportsRemoveTheirFile(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	if err := store.SaveReports(mailbox.Reports{"m1": time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveReports(mailbox.Reports{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ReportsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the reports file of no waiting message is still there: %v", err)
	}
}
