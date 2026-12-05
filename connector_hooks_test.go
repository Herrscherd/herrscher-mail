package mail

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTheMailboxIsSyncedEveryFiveMinutes(t *testing.T) {
	if got := testConnector("", nil).SyncEvery(); got != 5*time.Minute {
		t.Fatalf("SyncEvery = %v, want 5m", got)
	}
}

func TestHoldsReportsOnlyAMailboxThatExists(t *testing.T) {
	dir := t.TempDir()
	name := mustName(t, "work")
	ctx := context.Background()
	held, err := testConnector("", nil).Holds(ctx, dir, name)
	if err != nil || held {
		t.Fatalf("Holds before the mailbox exists = %v, %v, want false and no error", held, err)
	}
	if err := os.Mkdir(filepath.Join(dir, name.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err = testConnector("", nil).Holds(ctx, dir, name)
	if err != nil || !held {
		t.Fatalf("Holds once the mailbox exists = %v, %v, want true and no error", held, err)
	}
}
