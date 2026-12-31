package mail

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func imapDriveBox(t *testing.T, drive *fakeDrive) *smtpBox {
	t.Helper()
	return newSMTPBoxWith(t, map[string]string{settingDrive: testDrive}, fakePeers{value: drive})
}

func driveQueue(t *testing.T, box *smtpBox, names ...string) mailbox.Draft {
	t.Helper()
	draft := box.draft(map[string]string{paramRecipients: smtpFriend + ", bob@partner.test"})
	for _, name := range names {
		if _, err := attachAs(t, box.instance, box.config, draft.ID, name, attachAsLink); err != nil {
			t.Fatal(err)
		}
	}
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, box.instance, box.config, operationSend, values); err != nil {
		t.Fatalf("send = %v", err)
	}
	return draft
}

func TestAnIMAPLinkLeavesAsALinkAndTheSentCopyHoldsIt(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	if drive.depositCount() != 1 || len(drive.unshares) != 0 {
		t.Fatalf("deposits = %d, unshares = %v, want one deposit and no take back", drive.depositCount(), drive.unshares)
	}
	delivered := box.smtp.sentDeliveries()
	if len(delivered) != 1 {
		t.Fatalf("deliveries = %d, want one", len(delivered))
	}
	if !strings.Contains(delivered[0].data, "rapport.pdf : "+fakeLinkBase) {
		t.Errorf("the delivered body lacks the link line")
	}
	if strings.Contains(delivered[0].data, "contenu") {
		t.Error("the delivered message carries the content of the linked file")
	}
	if copies := box.sentCopies(); len(copies) != 1 || !strings.Contains(copies[0], fakeLinkBase) {
		t.Errorf("sent copy = %d, want one copy holding the link", len(copies))
	}
}

func TestAPassingFailureAfterTheShareReusesTheLink(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = smtpFriend })
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = "" })
	backdate(t, box.config, draft.ID, time.Now().Add(-time.Minute))
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if drive.depositCount() != 1 || drive.shares != 1 {
		t.Fatalf("deposits = %d, shares = %d, want one each across two attempts", drive.depositCount(), drive.shares)
	}
	if got := len(box.smtp.sentDeliveries()); got != 1 {
		t.Fatalf("deliveries = %d, want the message once", got)
	}
	if notices := box.notices(); noticesWithKey(notices, keyNoticeLinkRefused)+noticesWithKey(notices, keyNoticeLinkUnknown) != 0 {
		t.Fatalf("a passing failure raised a link notice: %+v", notices)
	}
}

func TestAnExclusionAfterAPassingFailureBlocksAndTakesBackTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = smtpFriend })
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	if err := box.syncWith(box.excludingPartners()); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, box.config, draft.ID).State; got != mailbox.OutgoingBlocked {
		t.Fatalf("state = %s, want blocked", got)
	}
	if got := drive.unsharedAddresses(); !containsAll(got, smtpFriend, "bob@partner.test") {
		t.Fatalf("unshared = %v, want the access given to both recipients taken back", got)
	}
	if _, err := box.instance.Run(t.Context(), operationCancel, draftCall(t, box.config, map[string]string{paramID: draft.ID})); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if got := len(drive.unshares); got != 1 {
		t.Fatalf("take backs = %d, want the one made when the message was blocked", got)
	}
}

func TestABlockedMessageTriesAgainToTakeBackTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = smtpFriend })
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	drive.unshareErr = errors.New("the drive is down")
	excluding := box.excludingPartners()
	if err := box.syncWith(excluding); err != nil {
		t.Fatal(err)
	}
	if got := noticesWithKey(box.notices(), keyNoticeLinkAccess); got != 1 {
		t.Fatalf("access notices = %d, want one", got)
	}
	drive.unshareErr = nil
	if err := box.syncWith(excluding); err != nil {
		t.Fatal(err)
	}
	record := recordOf(t, box.config, draft.ID)
	if record.State != mailbox.OutgoingBlocked || len(record.HeldAddresses()) != 0 {
		t.Fatalf("state = %s, addresses still held = %v, want blocked and none", record.State, record.HeldAddresses())
	}
}

func TestAnExcludedRecipientBlocksBeforeAnyDeposit(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	draft := driveQueue(t, box, "rapport.pdf")
	backdate(t, box.config, draft.ID, time.Now().Add(-time.Second))
	if err := box.syncWith(box.excludingPartners()); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, box.config, draft.ID).State; got != mailbox.OutgoingBlocked {
		t.Fatalf("state = %s, want blocked", got)
	}
	if drive.depositCount() != 0 || drive.shares != 0 {
		t.Fatalf("deposits = %d, shares = %d, want none", drive.depositCount(), drive.shares)
	}
}

func TestALateReturnAfterAPassingFailureTakesBackTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = smtpFriend })
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	backdate(t, box.config, draft.ID, time.Now().Add(-2*time.Hour))
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if got := drive.unsharedAddresses(); len(got) == 0 {
		t.Fatal("a late return kept the access given to the recipients")
	}
	if _, err := runDraftOp(t, box.instance, box.config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back: %v", err)
	}
}

func TestAnUncertainSendResolvedToTheDraftTakesBackTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.cutAfterData = true })
	draft := driveQueue(t, box, "rapport.pdf")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, box.config, draft.ID).State; got != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain", got)
	}
	if got := drive.unsharedAddresses(); len(got) != 0 {
		t.Fatalf("an uncertain send took access back before a decision: %v", got)
	}
	if _, err := box.instance.Run(t.Context(), operationResolve, draftCall(t, box.config, map[string]string{paramID: draft.ID, paramAs: resolvedDraft})); err != nil {
		t.Fatalf("resolve = %v", err)
	}
	if got := drive.unsharedAddresses(); !containsAll(got, smtpFriend, "bob@partner.test") {
		t.Fatalf("unshared = %v, want both recipients taken back", got)
	}
}

func TestAnUnshareFailureKeepsTheDraftAndNamesTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	box.smtp.behave(func(b *smtpBehaviour) { b.deferRecipient = smtpFriend })
	draft := driveQueue(t, box, "rapport.pdf")
	drive.unshareErr = errors.New("the drive is down")
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	backdate(t, box.config, draft.ID, time.Now().Add(-2*time.Hour))
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, box.instance, box.config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back after a failed take back: %v", err)
	}
	notices := box.notices()
	if noticesWithKey(notices, keyNoticeLinkAccess) != 1 {
		t.Fatalf("notices = %+v, want one access notice", notices)
	}
	for _, notice := range notices {
		if notice.Key == keyNoticeLinkAccess && notice.Params[paramLinkFile] != drive.deposits[0] {
			t.Fatalf("file named = %v, want the name of the file on the drive %q", notice.Params[paramLinkFile], drive.deposits[0])
		}
	}
}

func TestReadingAndCheckingADraftNeverCallTheDrive(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	draft := box.draft(map[string]string{paramRecipients: smtpFriend})
	if _, err := attachAs(t, box.instance, box.config, draft.ID, "rapport.pdf", attachAsLink); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{operationDraftRead, operationCheck, operationDrafts} {
		values := map[string]string{paramID: draft.ID}
		if _, err := runDraftOp(t, box.instance, box.config, op, values); err != nil {
			t.Fatalf("%s = %v", op, err)
		}
	}
	if drive.depositCount() != 0 || drive.shares != 0 || len(drive.unshares) != 0 {
		t.Fatalf("the drive was called: deposits %d, shares %d, unshares %v", drive.depositCount(), drive.shares, drive.unshares)
	}
}

func containsAll(list []string, want ...string) bool {
	for _, item := range want {
		if !containsString(list, item) {
			return false
		}
	}
	return true
}

func containsString(list []string, item string) bool {
	for _, value := range list {
		if value == item {
			return true
		}
	}
	return false
}

func TestAStopDuringTheTakeBackIsFinishedByTheNextPass(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	draft := driveQueue(t, box, "rapport.pdf")
	record := recordOf(t, box.config, draft.ID)
	record.State = mailbox.OutgoingReturning
	record.Notice = nil
	record = record.StartDeposit(0, "rapport-abcd1234.pdf").FinishDeposit(0, "Herrscher/rapport-abcd1234.pdf").StartShare(0, []string{smtpFriend}).FinishShare(0, fakeLinkBase+"x", []string{smtpFriend})
	if err := draftStore(instanceRoot(box.config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if got := drive.unsharedAddresses(); !containsString(got, smtpFriend) {
		t.Fatalf("unshared = %v, want the interrupted return to take the access back", got)
	}
	if _, err := draftStore(instanceRoot(box.config)).Outgoing(draft.ID); err == nil {
		t.Fatal("the returned record is still in the outbox")
	}
}

func TestAStopAfterTheLastShareIsUncertainAndKeepsTheAccess(t *testing.T) {
	drive := newFakeDrive()
	box := imapDriveBox(t, drive)
	draft := driveQueue(t, box, "rapport.pdf")
	record := recordOf(t, box.config, draft.ID)
	record.State = mailbox.OutgoingSending
	record = record.StartDeposit(0, "rapport-abcd1234.pdf").FinishDeposit(0, "Herrscher/rapport-abcd1234.pdf").StartShare(0, []string{smtpFriend}).FinishShare(0, fakeLinkBase+"x", []string{smtpFriend})
	record.Departs = time.Now().Add(-time.Minute)
	if err := draftStore(instanceRoot(box.config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, box.config, draft.ID).State; got != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain after the last share", got)
	}
	if got := drive.unsharedAddresses(); len(got) != 0 {
		t.Fatalf("an uncertain message took access back: %v", got)
	}
}
