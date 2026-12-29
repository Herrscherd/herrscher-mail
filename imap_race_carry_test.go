package mail

import (
	"slices"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestIMAPRetiredIdentityMovedOnSurvivesThePurge(t *testing.T) {
	box := newCarryBox(t)
	box.fake.addFolder("Trash", imapAttrTrash)
	moved := false
	box.fake.setSearchHook(func() {
		if moved {
			return
		}
		moved = true
		if err := box.archive(t); err != nil {
			t.Errorf("archive during the pass = %v, want nil", err)
		}
	})
	if _, err := passIMAP(t, box.a); err != nil {
		t.Fatalf("pass during the move = %v, want nil", err)
	}
	arrival := box.state(t).Folders["Archive"].Known[1]
	if arrival == "" || arrival == box.message.ID {
		t.Fatalf("Archive UID 1 holds %q after the pass, want a new identity", arrival)
	}

	trashing := editCall(t, box.config, mailbox.FolderArchive, map[string]string{paramIDs: arrival, paramTo: mailbox.FolderTrash})
	if _, err := move(t.Context(), box.a, trashing); err != nil {
		t.Fatalf("trash the arrival = %v, want nil", err)
	}
	if _, err := passIMAP(t, box.a); err != nil {
		t.Fatalf("pass after the trash = %v, want nil", err)
	}

	if _, err := box.library(t).Get(arrival); err != nil {
		t.Fatalf("the trashed message was removed by the pass: %v", err)
	}
	if trashed := identitiesOf(box.state(t).Folders["Trash"].Known); !slices.Contains(trashed, arrival) {
		t.Fatalf("Trash holds %v, want the trashed identity %q", trashed, arrival)
	}
}

func TestIMAPArrivalFlagsAreRefreshedWhenAMoveLandsDuringAPass(t *testing.T) {
	box := newCarryBox(t)
	box.fake.setCondstore()
	searches := 0
	box.fake.setSearchHook(func() {
		searches++
		if searches != 2 {
			return
		}
		if err := box.archive(t); err != nil {
			t.Errorf("archive during the pass = %v, want nil", err)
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
	if slices.Contains(message.LabelIDs, mailbox.InboxLabel) {
		t.Fatalf("labels of the moved message = %v, want the Archive labels without %s", message.LabelIDs, mailbox.InboxLabel)
	}
}
