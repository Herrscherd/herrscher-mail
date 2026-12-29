package mail

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

type carryBox struct {
	fake     *fakeIMAP
	config   connector.Config
	a        *account
	inbox    *fakeIMAPFolder
	archived *fakeIMAPFolder
	message  mailbox.Message
}

func newCarryBox(t *testing.T) carryBox {
	t.Helper()
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	syncIMAP(t, a)
	return carryBox{fake: fake, config: config, a: a, inbox: inbox, archived: archive, message: message}
}

func sameJSON(a, b any) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

func (b carryBox) archive(t *testing.T) error {
	t.Helper()
	call := editCall(t, b.config, mailbox.FolderInbox, map[string]string{paramIDs: b.message.ID, paramTo: mailbox.FolderArchive})
	_, err := move(t.Context(), b.a, call)
	return err
}

func (b carryBox) library(t *testing.T) *library {
	t.Helper()
	lib, err := b.a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func (b carryBox) state(t *testing.T) imapState {
	t.Helper()
	state, err := b.library(t).imapState()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func (b carryBox) journal(t *testing.T) []imapMove {
	t.Helper()
	moves, err := b.library(t).imapMoves()
	if err != nil {
		t.Fatal(err)
	}
	return moves
}

func TestIMAPMoveJournalsTheArrivalAndLeavesImapJSONAlone(t *testing.T) {
	box := newCarryBox(t)
	before := box.state(t)
	identity := before.Folders["INBOX"].Known[1]

	if err := box.archive(t); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	want := []imapMove{{Identity: identity, Folder: "Archive", Validity: 1, UID: 1}}
	if got := box.journal(t); !slices.Equal(got, want) {
		t.Fatalf("journal = %+v, want %+v", got, want)
	}
	after := box.state(t)
	if !sameJSON(before, after) {
		t.Fatalf("imap.json changed by the writer: before %+v, after %+v", before, after)
	}
}

func TestIMAPMoveWithoutCOPYUIDJournalsNothingAndSucceeds(t *testing.T) {
	box := newCarryBox(t)
	box.fake.setCopyUIDOmitted(true)

	if err := box.archive(t); err != nil {
		t.Fatalf("archive without COPYUID = %v, want nil", err)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want nothing without COPYUID", got)
	}
	if got := box.fake.uidsIn(box.archived); len(got) != 1 {
		t.Fatalf("Archive holds %v, want the moved message", got)
	}
}

func TestIMAPPassCarriesTheIdentityOfAMovedMessage(t *testing.T) {
	box := newCarryBox(t)
	identity := box.state(t).Folders["INBOX"].Known[1]
	if err := box.archive(t); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}

	lib := syncIMAP(t, box.a)
	listed := lib.List()
	if len(listed) != 1 || listed[0].ID != box.message.ID {
		t.Fatalf("after the pass the library holds %d messages, want the moved one with ID %q", len(listed), box.message.ID)
	}
	state := box.state(t)
	if state.Folders["Archive"].Known[1] != identity {
		t.Fatalf("Archive UID 1 carries %q, want the moved identity %q", state.Folders["Archive"].Known[1], identity)
	}
	if _, stillInInbox := state.Folders["INBOX"].Known[1]; stillInInbox {
		t.Fatal("INBOX still lists the moved identity")
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it emptied by the pass", got)
	}
}

func TestIMAPApplyingAMoveTwiceGivesTheSameState(t *testing.T) {
	move := imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 4}
	fresh := func() *imapSync {
		return &imapSync{state: imapState{Folders: map[string]*imapFolder{
			"INBOX":   {Validity: 1, Known: map[uint32]string{1: "mine"}},
			"Archive": {Validity: 1, Known: make(map[uint32]string)},
		}}}
	}
	once := fresh()
	once.applyMove(move)
	twice := fresh()
	twice.applyMove(move)
	twice.applyMove(move)
	if !sameJSON(once.state, twice.state) {
		t.Fatalf("applying twice = %+v, want %+v", twice.state, once.state)
	}
}

func TestIMAPArrivalTakenByAnotherIdentityRetiresIt(t *testing.T) {
	s := &imapSync{state: imapState{Folders: map[string]*imapFolder{
		"Archive": {Validity: 1, Known: map[uint32]string{4: "duplicate"}},
	}}}
	s.applyMove(imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 4})
	archive := s.state.Folders["Archive"]
	if archive.Known[4] != "mine" {
		t.Fatalf("arrival UID 4 carries %q, want %q", archive.Known[4], "mine")
	}
	if !slices.Equal(archive.Retired, []string{"duplicate"}) {
		t.Fatalf("Retired = %v, want the duplicate", archive.Retired)
	}
}

func TestIMAPJournalForAnotherValidityIsAbandoned(t *testing.T) {
	box := newCarryBox(t)
	identity := box.state(t).Folders["INBOX"].Known[1]
	if err := box.library(t).appendIMAPMove(imapMove{Identity: identity, Folder: "Archive", Validity: 9, UID: 1}); err != nil {
		t.Fatal(err)
	}

	syncIMAP(t, box.a)
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want the mismatched entry abandoned", got)
	}
	if got := box.state(t).Folders["Archive"].Known; len(got) != 0 {
		t.Fatalf("Archive knows %v, want nothing from the abandoned entry", got)
	}
	if got := box.state(t).Folders["INBOX"].Known[1]; got != identity {
		t.Fatalf("INBOX UID 1 carries %q, want the message kept at %q", got, identity)
	}
}

func TestIMAPTwoWritesWithoutSyncTargetTheArchivedCopy(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	arrival := box.journal(t)[0].UID

	read := editCall(t, box.config, mailbox.FolderArchive, map[string]string{paramIDs: box.message.ID, paramTo: choiceRead})
	if _, err := mark(t.Context(), box.a, read); err != nil {
		t.Fatalf("mark read after the archive = %v, want nil", err)
	}
	if got := box.fake.flagsOf(box.archived, arrival); !hasFlag(got, imap.FlagSeen) {
		t.Fatalf("archived copy flags = %v, want \\Seen", got)
	}
}

func TestIMAPSyncDuringAMoveKeepsTheMessage(t *testing.T) {
	box := newCarryBox(t)
	moved := false
	box.fake.setSearchHook(func() {
		if moved {
			return
		}
		moved = true
		if err := box.archive(t); err != nil {
			t.Errorf("archive during the sync = %v, want nil", err)
		}
	})

	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the message was deleted during the move: %v", err)
	}

	lib = syncIMAP(t, box.a)
	listed := lib.List()
	if len(listed) != 1 || listed[0].ID != box.message.ID {
		t.Fatalf("after the next pass the library holds %d messages, want the moved one", len(listed))
	}
}

func TestIMAPUnreadableJournalIsRefusedBeforeAnyWrite(t *testing.T) {
	box := newCarryBox(t)
	path := filepath.Join(box.a.root, imapMovesFile)
	garbage := []byte("{not json")
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := box.archive(t); !errors.Is(err, ErrIMAPMoves) {
		t.Fatalf("archive with an unreadable journal = %v, want ErrIMAPMoves", err)
	}
	for _, verb := range []string{"UID MOVE", "UID COPY", "UID STORE", "STORE", "EXPUNGE"} {
		if n := box.fake.sent(verb); n != 0 {
			t.Fatalf("%s sent %d times, want no server write", verb, n)
		}
	}
	if _, err := passIMAP(t, box.a); !errors.Is(err, ErrIMAPMoves) {
		t.Fatalf("pass with an unreadable journal = %v, want ErrIMAPMoves", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, garbage) {
		t.Fatalf("journal = %q (%v), want the unreadable file kept untouched", got, err)
	}
}

func TestIMAPFlagRefreshKeepsRulesSeenAndSnoozeOfAMovedMessage(t *testing.T) {
	box := newCarryBox(t)
	if err := box.archive(t); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	arrival := box.journal(t)[0].UID
	lib := box.library(t)
	message, err := lib.Get(box.message.ID)
	if err != nil {
		t.Fatal(err)
	}
	message.RulesSeen = []string{"rule-a"}
	if err = lib.Put(message); err != nil {
		t.Fatal(err)
	}
	until := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err = lib.SaveSnoozes(mailbox.Snoozes{box.message.ID: until}); err != nil {
		t.Fatal(err)
	}
	box.fake.setFlags(box.archived, arrival, imap.FlagSeen)

	syncIMAP(t, box.a)
	lib = box.library(t)
	kept, err := lib.Get(box.message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(kept.RulesSeen, []string{"rule-a"}) {
		t.Fatalf("RulesSeen after the flag refresh = %v, want [rule-a]", kept.RulesSeen)
	}
	snoozes, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	if got, waiting := snoozes[box.message.ID]; !waiting || !got.Equal(until) {
		t.Fatalf("snooze after the flag refresh = %v (%t), want %v kept", got, waiting, until)
	}
}

func TestIMAPMoveWithAnotherValidityChangesNothing(t *testing.T) {
	state := func() imapState {
		return imapState{Folders: map[string]*imapFolder{
			"INBOX":   {Validity: 1, Known: map[uint32]string{1: "mine"}},
			"Archive": {Validity: 1, Known: make(map[uint32]string)},
		}}
	}
	s := &imapSync{state: state()}
	s.applyMove(imapMove{Identity: "mine", Folder: "Archive", Validity: 9, UID: 1})
	if want := state(); !sameJSON(s.state, want) {
		t.Fatalf("state after a move in another validity = %+v, want unchanged %+v", s.state, want)
	}
}
