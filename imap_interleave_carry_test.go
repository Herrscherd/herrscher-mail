package mail

import (
	"slices"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestIMAPMoveDuringAPassKeepsTheIdentityOfTheSource(t *testing.T) {
	box := newCarryBox(t)
	moved := false
	box.fake.setSearchHook(func() {
		if moved {
			return
		}
		moved = true
		if err := box.archive(t, box.message.ID); err != nil {
			t.Errorf("archive during the pass = %v, want nil", err)
		}
	})
	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}

	state := box.state(t)
	if state.Folders["Archive"].Known[1] != box.message.ID {
		t.Fatalf("Archive UID 1 carries %q after the pass, want the identity %q", state.Folders["Archive"].Known[1], box.message.ID)
	}
	if _, stillInInbox := state.Folders["INBOX"].Known[1]; stillInInbox {
		t.Fatal("INBOX still lists the moved identity at the end of the pass")
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the moved message is unreadable after the pass: %v", err)
	}
	if got := box.journal(t); len(got) != 0 {
		t.Fatalf("journal = %+v, want it emptied by the pass", got)
	}
	if listed := syncIMAP(t, box.a).List(); len(listed) != 1 || listed[0].ID != box.message.ID {
		t.Fatalf("after the next pass the library holds %d messages, want the moved one", len(listed))
	}
}

func TestIMAPMoveDuringAPassKeepsTheIdentityWhenTheArrivalIsReadFirst(t *testing.T) {
	box := newCarryBox(t)
	box.fake.add(box.inbox, fakeRawFrom("bob@example.test", "Second", "body"))
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	moved := false
	box.fake.setSearchHook(func() {
		if moved {
			return
		}
		moved = true
		back := editCall(t, box.config, mailbox.FolderArchive, map[string]string{paramIDs: box.message.ID, paramTo: mailbox.FolderInbox})
		if _, err := move(t.Context(), box.a, back); err != nil {
			t.Errorf("move back during the pass = %v, want nil", err)
		}
	})
	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}
	if _, err := lib.Get(box.message.ID); err != nil {
		t.Fatalf("the moved message is unreadable after the pass: %v", err)
	}
	state := box.state(t)
	if _, stillInArchive := state.Folders["Archive"].Known[1]; stillInArchive {
		t.Fatal("Archive still lists the moved identity at the end of the pass")
	}
	if state.Folders["INBOX"].Known[3] != box.message.ID {
		t.Fatalf("INBOX UID 3 carries %q, want the identity %q", state.Folders["INBOX"].Known[3], box.message.ID)
	}

	if listed := syncIMAP(t, box.a).List(); len(listed) != 2 {
		t.Fatalf("after the next pass the library holds %d messages, want 2", len(listed))
	}
}

func TestIMAPMoveInTheWindowConvergesOnTheNextPass(t *testing.T) {
	box := newCarryBox(t)
	moved := false
	box.fake.setExamineHook(func(name string) {
		if name != "Archive" || moved {
			return
		}
		moved = true
		if err := box.archive(t, box.message.ID); err != nil {
			t.Errorf("archive before the arrival is examined = %v, want nil", err)
		}
	})
	if _, err := passIMAP(t, box.a); err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}
	lib, err := passIMAP(t, box.a)
	if err != nil {
		t.Fatalf("next pass = %v, want nil", err)
	}

	listed := lib.List()
	if len(listed) != 1 || listed[0].ID != box.message.ID {
		t.Fatalf("after the next pass the library holds %d messages, want the moved one with ID %q", len(listed), box.message.ID)
	}
	state := box.state(t)
	if state.Folders["Archive"].Known[1] != box.message.ID {
		t.Fatalf("Archive UID 1 carries %q, want %q", state.Folders["Archive"].Known[1], box.message.ID)
	}
	if _, stillInInbox := state.Folders["INBOX"].Known[1]; stillInInbox {
		t.Fatal("INBOX still lists the moved identity")
	}
}

func TestIMAPArrivalFlagsAreRefreshedWhenAMoveLandsDuringAPass(t *testing.T) {
	box := newCarryBox(t)
	box.fake.setCondstore()
	moved := false
	box.fake.setExamineHook(func(name string) {
		if name != "Archive" || moved {
			return
		}
		moved = true
		if err := box.archive(t, box.message.ID); err != nil {
			t.Errorf("archive before the arrival is examined = %v, want nil", err)
		}
	})
	if _, err := passIMAP(t, box.a); err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}
	if _, err := passIMAP(t, box.a); err != nil {
		t.Fatalf("next pass = %v, want nil", err)
	}

	message, err := box.library(t).Get(box.message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := imapFolderLabelPrefix + "Archive"; !slices.Contains(message.LabelIDs, want) {
		t.Fatalf("labels of the moved message = %v, want %s", message.LabelIDs, want)
	}
	if stale := imapFolderLabelPrefix + "INBOX"; slices.Contains(message.LabelIDs, stale) {
		t.Fatalf("labels of the moved message = %v, still hold %s", message.LabelIDs, stale)
	}
}
