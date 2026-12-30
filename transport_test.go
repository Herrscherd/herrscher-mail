package mail

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type recordedSend struct {
	thread string
	raw    []byte
}

type recordingCourier struct {
	dialErr    error
	sendErr    error
	keepErr    error
	noBcc      bool
	beforeKeep func()
	dials      int
	sends      []recordedSend
	keeps      []recordedSend
}

func (c *recordingCourier) accepts(int) error { return nil }

func (c *recordingCourier) dial(context.Context) (transport, error) {
	c.dials++
	if c.dialErr != nil {
		return nil, c.dialErr
	}
	return recordingTransport{courier: c}, nil
}

type recordingTransport struct {
	courier *recordingCourier
}

func (t recordingTransport) send(_ context.Context, mail outgoingMail) error {
	t.courier.sends = append(t.courier.sends, recordedSend{thread: mail.threadID, raw: mail.raw})
	return t.courier.sendErr
}

func (t recordingTransport) keep(_ context.Context, _ string, raw []byte) error {
	if t.courier.beforeKeep != nil {
		t.courier.beforeKeep()
	}
	t.courier.keeps = append(t.courier.keeps, recordedSend{raw: raw})
	return t.courier.keepErr
}

func (t recordingTransport) sendAs(context.Context) ([]Alias, error) {
	return nil, nil
}

func (t recordingTransport) carriesBcc() bool {
	return !t.courier.noBcc
}

func (recordingTransport) close() {}

func departingAccount(t *testing.T, config connector.Config, fake *fakeGmail, courier *recordingCourier) *account {
	t.Helper()
	server := httptest.NewServer(http.Handler(fake))
	t.Cleanup(server.Close)
	box, err := newAccount(config, server.URL+"/users/me", server.Client(), time.Millisecond, tokenSecrets{token: fake.token}, newGuardTable(time.Hour), disk.OSFiles(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	box.courier = courier
	return box
}

func dueDraft(t *testing.T, instance *connector.Instance, config connector.Config, attachment string) mailbox.Draft {
	t.Helper()
	return dueDraftWith(t, instance, config, attachment, nil)
}

func dueDraftWith(t *testing.T, instance *connector.Instance, config connector.Config, attachment string, extra map[string]string) mailbox.Draft {
	t.Helper()
	fields := map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps du message",
	}
	maps.Copy(fields, extra)
	draft := createDraft(t, instance, config, fields)
	if attachment != "" {
		if _, err := attachTo(t, instance, config, draft.ID, "notes.txt", strings.NewReader(attachment)); err != nil {
			t.Fatal(err)
		}
	}
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, instance, config, operationSend, values); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	return draft
}

func TestThePortSendsOneMessageOnTheDraftThreadAndNeverTwice(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "")
	courier := &recordingCourier{}
	box := departingAccount(t, config, fake, courier)
	for range 2 {
		if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
			t.Fatalf("depart = %v", err)
		}
	}
	if len(courier.sends) != 1 {
		t.Fatalf("sends = %d, want one", len(courier.sends))
	}
	if courier.sends[0].thread != draft.ThreadID {
		t.Fatalf("thread = %q, want %q", courier.sends[0].thread, draft.ThreadID)
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingSent {
		t.Fatalf("state = %s, want sent", state)
	}
}

func TestAFailedDialLeavesTheMessageQueuedAndDefersTheNextDial(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "")
	courier := &recordingCourier{dialErr: errors.New("no token")}
	box := departingAccount(t, config, fake, courier)
	if err := box.outbox().depart(t.Context(), draft.ID); err == nil {
		t.Fatal("depart = nil, want the dial failure")
	}
	if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
		t.Fatalf("depart = %v, want the retry held back", err)
	}
	if courier.dials != 1 {
		t.Fatalf("dials = %d, want one until the retry delay has passed", courier.dials)
	}
	if len(courier.sends) != 0 {
		t.Fatalf("sends = %d, want none", len(courier.sends))
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued", state)
	}
}

func TestAPortRefusalReturnsTheDraftWithItsAttachmentsAndANotice(t *testing.T) {
	instance, conn, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "hello")
	courier := &recordingCourier{sendErr: errSendRefused}
	box := departingAccount(t, config, fake, courier)
	if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
		t.Fatalf("depart = %v, want the refusal settled", err)
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID})
	if err != nil {
		t.Fatalf("a refused message is not back in the drafts: %v", err)
	}
	if got := decoded[mailbox.Draft](t, read.Data); len(got.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want the one attachment back", got.Attachments)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeRefused {
		t.Fatalf("notices = %+v, want one refused notice", notices)
	}
}

func TestASenderNoLongerVerifiedAtDepartureIsRefusedWithoutSending(t *testing.T) {
	instance, conn, config, fake := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: teamAlias, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps du message",
	})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	courier := &recordingCourier{}
	box := departingAccount(t, config, fake, courier)
	if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
		t.Fatalf("depart = %v, want the refusal settled", err)
	}
	if len(courier.sends) != 0 {
		t.Fatalf("sends = %d, want none from a sender no longer verified", len(courier.sends))
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeRefused {
		t.Fatalf("notices = %+v, want one refused notice", notices)
	}
}

func TestAMessageAlreadyClaimedIsNotClaimedAgain(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "")
	box := departingAccount(t, config, fake, &recordingCourier{})
	ob := box.outbox()
	if _, claimed, err := ob.claim(draft.ID, time.Now()); err != nil || !claimed {
		t.Fatalf("first claim = %v, %v, want claimed", claimed, err)
	}
	if _, claimed, err := ob.claim(draft.ID, time.Now()); err != nil || claimed {
		t.Fatalf("second claim = %v, %v, want not claimed", claimed, err)
	}
}

func TestTheSMTPSendOfABccDraftNamesNoBccHeader(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	draft := dueDraftWith(t, instance, config, "", map[string]string{paramBcc: "carol@partner.test"})
	courier := &recordingCourier{noBcc: true}
	box := departingAccount(t, config, fake, courier)
	if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
		t.Fatalf("depart = %v", err)
	}
	if len(courier.sends) != 1 {
		t.Fatalf("sends = %d, want one", len(courier.sends))
	}
	if raw := courier.sends[0].raw; bytes.Contains(raw, []byte("Bcc:")) {
		t.Fatalf("the SMTP message names a Bcc header:\n%s", raw)
	}
}

func TestACopyThatFailsToBeKeptRaisesANoticeAndIsNeverResent(t *testing.T) {
	instance, conn, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "")
	courier := &recordingCourier{keepErr: errors.New("sent folder unreachable")}
	box := departingAccount(t, config, fake, courier)
	for range 2 {
		if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
			t.Fatalf("depart = %v", err)
		}
	}
	if len(courier.sends) != 1 {
		t.Fatalf("sends = %d, want one", len(courier.sends))
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingSent {
		t.Fatalf("state = %s, want sent", state)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeCopy {
		t.Fatalf("notices = %+v, want one copy notice", notices)
	}
}

func TestTheSentStateIsSavedBeforeTheCopyIsKept(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	draft := dueDraft(t, instance, config, "")
	var stateAtKeep mailbox.OutgoingState
	courier := &recordingCourier{beforeKeep: func() { stateAtKeep = recordOf(t, config, draft.ID).State }}
	box := departingAccount(t, config, fake, courier)
	if err := box.outbox().depart(t.Context(), draft.ID); err != nil {
		t.Fatalf("depart = %v", err)
	}
	if len(courier.keeps) != 1 {
		t.Fatalf("keeps = %d, want one", len(courier.keeps))
	}
	if stateAtKeep != mailbox.OutgoingSent {
		t.Fatalf("state while the copy is kept = %s, want sent", stateAtKeep)
	}
}
