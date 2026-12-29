package mail

import (
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const carryReplyID = "<reply@example.test>"

func TestIMAPThreadDigestSurvivesAMoveByThePlugin(t *testing.T) {
	box := newCarryBox(t)
	sent := time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC)
	box.fake.add(box.inbox, threadedRaw("alice@example.test", fakeIMAPUser, carryReplyID, "In-Reply-To: <Target@example.test>\r\nReferences: <Target@example.test>\r\n", "text/plain; charset=utf-8", sent))
	lib := syncIMAP(t, box.a)
	reply := carryReply(t, lib, box.message.ID)

	digest := editCall(t, box.config, mailbox.FolderInbox, map[string]string{paramID: reply.ID, paramSummary: "Le point de la semaine", paramPoints: "premier"})
	if _, err := digestOp(t.Context(), box.a, digest); err != nil {
		t.Fatalf("digest = %v, want nil", err)
	}

	if err := box.archiveMessage(t, reply.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	listing := carryThread(t, box, reply.ID)
	if len(listing.Messages) != 2 {
		t.Fatalf("thread holds %d messages after the pass, want both", len(listing.Messages))
	}
	if listing.Digest == nil || listing.Digest.Stale {
		t.Fatalf("digest = %+v after the pass, want the current summary still visible", listing.Digest)
	}
}

func carryReply(t *testing.T, lib *library, original string) mailbox.Message {
	t.Helper()
	listed := lib.List()
	for index := range listed {
		if listed[index].ID != original {
			return listed[index]
		}
	}
	t.Fatal("no reply in the library")
	return mailbox.Message{}
}

func (b carryBox) archiveMessage(t *testing.T, id string) error {
	t.Helper()
	call := editCall(t, b.config, mailbox.FolderInbox, map[string]string{paramIDs: id, paramTo: mailbox.FolderArchive})
	_, err := move(t.Context(), b.a, call)
	return err
}

func carryThread(t *testing.T, box carryBox, id string) threadListing {
	t.Helper()
	call := editCall(t, box.config, mailbox.FolderAll, map[string]string{paramID: id})
	output, err := threadOp(t.Context(), box.a, call)
	if err != nil {
		t.Fatal(err)
	}
	return decoded[threadListing](t, output.Data)
}
