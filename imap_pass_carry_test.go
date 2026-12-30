package mail

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestIMAPUnreadableJournalStopsThePassAndKeepsTheLocalState(t *testing.T) {
	box := newCarryBox(t)
	for _, uid := range box.fake.uidsIn(box.inbox) {
		box.fake.remove(box.inbox, uid)
	}
	statePath := filepath.Join(box.a.root, imapStateFile)
	journalPath := filepath.Join(box.a.root, imapMovesFile)
	garbage := []byte("{not json")
	if err := os.WriteFile(journalPath, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	stateBefore, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	lib, err := passIMAP(t, box.a)
	if !errors.Is(err, ErrIMAPMoves) {
		t.Fatalf("pass with an unreadable journal = %v, want ErrIMAPMoves", err)
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the message removed from the server is dropped locally by a refused pass: %v", err)
	}
	if got, err := os.ReadFile(statePath); err != nil || !bytes.Equal(got, stateBefore) {
		t.Fatalf("imap.json = %q (%v), want it untouched by the refused pass", got, err)
	}
	if got, err := os.ReadFile(journalPath); err != nil || !bytes.Equal(got, garbage) {
		t.Fatalf("journal = %q (%v), want the unreadable file kept untouched", got, err)
	}
}

func TestIMAPBudgetStopAfterTheJournalConvergesOnTheNextPass(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	for i := range imapPassMessages {
		box.fake.add(box.inbox, fakeRawFrom("bob@example.test", fmt.Sprintf("Bulk %d", i), "body"))
	}

	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("budget-stopped pass = %v, want nil", err)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v after the INBOX read, want it applied before the budget stopped the pass", got)
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the moved message is lost by the budget-stopped pass: %v", err)
	}

	for range 10 {
		lib = syncIMAP(t, box.a)
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the moved message is lost after convergence: %v", err)
	}
	if got := len(lib.List()); got != imapPassMessages+1 {
		t.Fatalf("the library holds %d messages, want the %d bulk messages and the moved one", got, imapPassMessages)
	}
	if got := len(box.state(t).Folders["Archive"].Known); got != 1 {
		t.Fatalf("Archive has %d local entries, want the one moved message", got)
	}
}

func TestIMAPUIDValidityChangeInsideAPassDropsTheJournaledIdentity(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	box.fake.setExamineHook(func(name string) {
		if name == "Archive" {
			box.fake.setValidity(box.archived, 7)
		}
	})

	lib := syncIMAP(t, box.a)
	box.fake.setExamineHook(nil)
	if _, err := lib.Get(box.message.ID); err == nil {
		t.Fatal("the identity journaled under the old UIDVALIDITY survives a change made inside the pass")
	}
	if got := len(lib.List()); got != 1 {
		t.Fatalf("the library holds %d messages, want the one copy under the new UIDVALIDITY", got)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it drained", got)
	}
}
