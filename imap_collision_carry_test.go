package mail

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func putStored(t *testing.T, lib *library, id, messageID string) {
	t.Helper()
	if err := lib.Put(mailbox.Message{ID: id, MessageID: messageID}); err != nil {
		t.Fatal(err)
	}
}

func TestIMAPArrivalOnAnOccupiedUIDIsTakenOnlyForTheSameMessage(t *testing.T) {
	cases := []struct {
		name      string
		heldID    string
		mineID    string
		damage    func(t *testing.T, path string)
		wantMoved bool
		wantErr   bool
	}{
		{name: "another Message-ID abandons the move", heldID: "<held@example.test>", mineID: "<mine@example.test>", wantMoved: false},
		{name: "empty Message-IDs abandon the move", heldID: "", mineID: "", wantMoved: false},
		{name: "one empty Message-ID abandons the move", heldID: "", mineID: "<mine@example.test>", wantMoved: false},
		{name: "the same Message-ID is the same message", heldID: "<same@example.test>", mineID: "<same@example.test>", wantMoved: true},
		{
			name: "an unreadable message abandons the move", heldID: "<held@example.test>", mineID: "<mine@example.test>",
			damage: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "a disk read error is returned", heldID: "<held@example.test>", mineID: "<mine@example.test>", wantErr: true,
			damage: func(t *testing.T, path string) {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := newCarryBox(t)
			lib := box.library(t)
			putStored(t, lib, "held", tc.heldID)
			putStored(t, lib, "mine", tc.mineID)
			if tc.damage != nil {
				tc.damage(t, filepath.Join(box.a.root, storedMessagesDir, "held.json"))
			}
			s := &imapSync{lib: lib, state: imapState{Folders: map[string]*imapFolder{
				"INBOX":   {Validity: 1, Known: map[uint32]string{1: "mine"}},
				"Archive": {Validity: 1, Known: map[uint32]string{4: "held"}},
			}}}

			err := s.applyMove(imapMove{Identity: "mine", Folder: "Archive", Validity: 1, UID: 4})
			if tc.wantErr {
				if err == nil {
					t.Fatal("applyMove = nil, want the disk read error")
				}
			} else if err != nil {
				t.Fatalf("applyMove = %v, want nil", err)
			}

			archive := s.state.Folders["Archive"]
			if tc.wantMoved {
				if archive.Known[4] != "mine" || !slices.Equal(archive.Retired, []string{"held"}) {
					t.Fatalf("same message: Archive = %+v, want the move applied and the held identity retired", archive)
				}
				return
			}
			if archive.Known[4] != "held" || len(archive.Retired) != 0 {
				t.Fatalf("abandoned move: Archive = %+v, want the occupant kept and nothing retired", archive)
			}
			if s.state.Folders["INBOX"].Known[1] != "mine" {
				t.Fatalf("abandoned move: INBOX = %+v, want the origin untouched", s.state.Folders["INBOX"].Known)
			}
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
