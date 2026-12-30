package mail

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type collisionCase struct {
	name      string
	heldID    string
	mineID    string
	damage    func(t *testing.T, path string)
	wantMoved bool
	wantErr   bool
}

func putStored(t *testing.T, lib *library, id, messageID string) {
	t.Helper()
	if err := lib.Put(mailbox.Message{ID: id, MessageID: messageID}); err != nil {
		t.Fatal(err)
	}
}

func corruptStored(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func breakStored(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func collisionCases() []collisionCase {
	return []collisionCase{
		{name: "another Message-ID abandons the move", heldID: "<held@example.test>", mineID: "<mine@example.test>"},
		{name: "empty Message-IDs abandon the move"},
		{name: "one empty Message-ID abandons the move", mineID: "<mine@example.test>"},
		{name: "the same Message-ID is the same message", heldID: "<same@example.test>", mineID: "<same@example.test>", wantMoved: true},
		{name: "an unreadable message abandons the move", heldID: "<held@example.test>", mineID: "<mine@example.test>", damage: corruptStored},
		{name: "a disk read error is returned", heldID: "<held@example.test>", mineID: "<mine@example.test>", damage: breakStored, wantErr: true},
	}
}

func newCollisionSync(lib *library) *imapSync {
	return &imapSync{lib: lib, state: imapState{Folders: map[string]*imapFolder{
		"INBOX":   {Validity: 1, Known: map[uint32]string{1: "mine"}},
		"Archive": {Validity: 1, Known: map[uint32]string{4: "held"}},
	}}}
}

func assertCollisionMoved(t *testing.T, s *imapSync) {
	t.Helper()
	archive := s.state.Folders["Archive"]
	if archive.Known[4] != "mine" || !slices.Equal(archive.Retired, []string{"held"}) {
		t.Fatalf("same message: Archive = %+v, want the move applied and the held identity retired", archive)
	}
}

func assertCollisionAbandoned(t *testing.T, s *imapSync) {
	t.Helper()
	archive := s.state.Folders["Archive"]
	if archive.Known[4] != "held" || len(archive.Retired) != 0 {
		t.Fatalf("abandoned move: Archive = %+v, want the occupant kept and nothing retired", archive)
	}
	if s.state.Folders["INBOX"].Known[1] != "mine" {
		t.Fatalf("abandoned move: INBOX = %+v, want the origin untouched", s.state.Folders["INBOX"].Known)
	}
}

func runCollisionCase(t *testing.T, tc collisionCase) {
	t.Helper()
	box := newCarryBox(t)
	lib := box.library(t)
	putStored(t, lib, "held", tc.heldID)
	putStored(t, lib, "mine", tc.mineID)
	if tc.damage != nil {
		tc.damage(t, filepath.Join(box.a.root, storedMessagesDir, "held.json"))
	}
	s := newCollisionSync(lib)

	err := s.applyMove(imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 4})
	switch {
	case tc.wantErr && err == nil:
		t.Fatal("applyMove = nil, want the disk read error")
	case !tc.wantErr && err != nil:
		t.Fatalf("applyMove = %v, want nil", err)
	}

	if tc.wantMoved {
		assertCollisionMoved(t, s)
		return
	}
	assertCollisionAbandoned(t, s)
}

func TestIMAPArrivalOnAnOccupiedUIDIsTakenOnlyForTheSameMessage(t *testing.T) {
	for _, tc := range collisionCases() {
		t.Run(tc.name, func(t *testing.T) {
			runCollisionCase(t, tc)
		})
	}
}

func TestIMAPLyingCOPYUIDOnAnOccupiedUIDKeepsTheLiveMessage(t *testing.T) {
	box := newCarryBox(t)
	box.fake.add(box.archived, fakeRawFrom("bob@example.test", "Resident", "body"))
	syncIMAP(t, box.a)
	resident := box.state(t).Folders["Archive"].Known[1]
	box.fake.setCopyUIDLie(1)

	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)
	lib := syncIMAP(t, box.a)

	if _, err := lib.Get(resident); err != nil {
		t.Fatalf("the live message on the occupied UID is lost: %v", err)
	}
	if got := len(lib.List()); got != 2 {
		t.Fatalf("the library holds %d messages, want the resident and the moved one", got)
	}
}

func TestIMAPLyingCOPYUIDOnALiveSameMessageKeepsEveryServerUIDReadable(t *testing.T) {
	box := newCarryBox(t)
	resident := box.fake.add(box.archived, fakeRawFrom("bob@example.test", "Twin", "resident"))
	moved := box.fake.add(box.inbox, fakeRawFrom("bob@example.test", "Twin", "moved"))
	syncIMAP(t, box.a)
	state := box.state(t)
	residentID := state.Folders["Archive"].Known[resident]
	movedID := state.Folders["INBOX"].Known[moved]
	box.fake.setCopyUIDLie(resident)

	if err := box.archive(t, movedID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)
	lib := syncIMAP(t, box.a)

	archive := box.state(t).Folders["Archive"]
	uids := box.fake.uidsIn(box.archived)
	if len(uids) != 2 {
		t.Fatalf("Archive holds %v, want the resident and the moved copy", uids)
	}
	for _, uid := range uids {
		identity := archive.Known[uid]
		if identity == "" {
			t.Fatalf("server UID %d has no local entry", uid)
		}
		if _, err := lib.Get(identity); err != nil {
			t.Fatalf("server UID %d points to %q, which is unreadable: %v", uid, identity, err)
		}
	}
	if _, err := lib.Get(residentID); err == nil {
		t.Fatal("the resident identity survives, want it dropped: the lying COPYUID made the moved copy take its UID")
	}
}
