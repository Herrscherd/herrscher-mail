package mail

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestIMAPJournalKeepsOneEntryPerIdentityAndDropKeepsTheReplacement(t *testing.T) {
	box := newCarryBox(t)
	lib := box.library(t)
	first := imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 1}
	second := imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 5}
	if err := lib.appendIMAPMove(first); err != nil {
		t.Fatal(err)
	}
	if err := lib.appendIMAPMove(second); err != nil {
		t.Fatal(err)
	}
	if got := box.journal(t); !slices.Equal(got, []imapMove{second}) {
		t.Fatalf("journal = %+v, want only the replacement %+v", got, second)
	}

	if err := lib.dropIMAPMoves([]imapMove{first}); err != nil {
		t.Fatal(err)
	}
	if got := box.journal(t); !slices.Equal(got, []imapMove{second}) {
		t.Fatalf("after dropping the replaced entry the journal = %+v, want %+v kept", got, second)
	}
	if err := lib.dropIMAPMoves([]imapMove{second}); err != nil {
		t.Fatal(err)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it emptied", got)
	}
}

func TestIMAPTwoMovesJournaledConcurrentlyAreBothCarried(t *testing.T) {
	box := newCarryBox(t)
	box.fake.add(box.inbox, fakeRawFrom("bob@example.test", "Second", "body"))
	syncIMAP(t, box.a)
	known := box.state(t).Folders["INBOX"].Known
	identities := []string{known[1], known[2]}

	var group sync.WaitGroup
	errs := make(chan error, len(identities))
	for _, id := range identities {
		group.Add(1)
		go func() {
			defer group.Done()
			errs <- box.archive(t, id)
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent archive = %v, want nil", err)
		}
	}

	journal := box.journal(t)
	if len(journal) != len(identities) {
		t.Fatalf("journal holds %d entries, want one per moved message: %+v", len(journal), journal)
	}
	lib := syncIMAP(t, box.a)
	for _, id := range identities {
		if _, err := lib.Get(id); err != nil {
			t.Fatalf("moved message %q is lost after the pass: %v", id, err)
		}
	}
}

func TestIMAPJournalWriteFailureAfterAMoveIsAnUnknownOutcome(t *testing.T) {
	box := newCarryBox(t)
	journal := filepath.Join(box.a.root, imapMovesFile)
	box.fake.setMoveHook(func() {
		if err := os.Mkdir(journal, 0o700); err != nil {
			t.Errorf("replacing the journal = %v", err)
		}
	})

	err := box.archive(t, box.message.ID)
	var unknown *unknownOutcomeError
	if !errors.As(err, &unknown) {
		t.Fatalf("archive with an unwritable journal = %v, want an unknown outcome", err)
	}
	if got := box.fake.uidsIn(box.archived); len(got) != 1 {
		t.Fatalf("Archive holds %v, want the copy the server kept", got)
	}

	box.fake.setMoveHook(nil)
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	lib := syncIMAP(t, box.a)
	if got := len(lib.List()); got != 1 {
		t.Fatalf("after the pass the library holds %d messages, want the one copy", got)
	}
}

func TestIMAPRoundTripArchiveThenInboxKeepsTheIdentity(t *testing.T) {
	box := newCarryBox(t)
	box.fake.add(box.inbox, fakeRawFrom("bob@example.test", "Second", "body"))
	syncIMAP(t, box.a)
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	back := editCall(t, box.config, mailbox.FolderArchive, map[string]string{paramIDs: box.message.ID, paramTo: mailbox.FolderInbox})
	if _, err := move(t.Context(), box.a, back); err != nil {
		t.Fatalf("move back = %v, want nil", err)
	}
	lib := syncIMAP(t, box.a)

	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the round-tripped message is unreadable: %v", err)
	}
	if got := len(lib.List()); got != 2 {
		t.Fatalf("the library holds %d messages, want 2", got)
	}
	if got := box.state(t).Folders["INBOX"].Known[3]; got != box.message.ID {
		t.Fatalf("INBOX UID 3 carries %q, want the identity %q", got, box.message.ID)
	}
}

func TestIMAPJournalForAVanishedArrivalFolderIsDrained(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	box.fake.removeFolder(box.archived)

	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("pass with the arrival folder gone = %v, want nil", err)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it drained", got)
	}
	if _, err := lib.Get(box.message.ID); err == nil {
		t.Fatal("the message of a vanished folder is still in the library")
	}
}

func TestIMAPUIDValidityChangeAfterAJournaledMoveLeavesOneMessage(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	box.fake.setValidity(box.archived, 7)

	lib := syncIMAP(t, box.a)
	if got := len(lib.List()); got != 1 {
		t.Fatalf("after the validity change the library holds %d messages, want 1", got)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it drained", got)
	}
}

func TestIMAPMovedIdentityLeavesEveryRetiredList(t *testing.T) {
	s := &imapSync{state: imapState{Folders: map[string]*imapFolder{
		"Archive": {Validity: 1, Known: make(map[uint32]string), Retired: []string{"mine"}},
	}}}
	if err := s.applyMove(imapMove{Identity: "mine", Folder: "Trash", Validity: 9, UID: 3}); err != nil {
		t.Fatalf("applyMove = %v, want nil", err)
	}
	if got := s.state.Folders["Archive"].Retired; len(got) != 0 {
		t.Fatalf("Archive Retired = %v, want the moved identity removed", got)
	}
	if got := s.state.Folders["Trash"].Retired; len(got) != 0 {
		t.Fatalf("Trash Retired = %v, want nothing retired by the arrival", got)
	}
}
