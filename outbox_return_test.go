package mail

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

var errInjected = errors.New("injected failure")

func failWhere(t *testing.T, match func(op, name string) bool) {
	t.Helper()
	libraryFault = func(op, name string) error {
		if match(op, name) {
			return errInjected
		}
		return nil
	}
	t.Cleanup(func() { libraryFault = nil })
}

func onFile(op, name string) func(string, string) bool {
	return func(gotOp, gotName string) bool {
		return gotOp == op && gotName == name
	}
}

func clearFaults() {
	libraryFault = nil
}

func cancelDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) error {
	t.Helper()
	_, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: id})
	return err
}

func sendDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, draft Draft) error {
	t.Helper()
	_, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: alertExternalRecipient})
	return err
}

func assertDraftReadable(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) {
	t.Helper()
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: id}); err != nil {
		t.Fatalf("draft read = %v, want the draft back", err)
	}
}

func assertNoSend(t *testing.T, fake *fakeGmail) {
	t.Helper()
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want 0", got)
	}
}

func TestCancelWhenTheOutboxWriteFailsLeavesTheMessageQueued(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	failWhere(t, onFile("write", outboxFile(draft.ID)))
	if err := cancelDraft(t, instance, config, draft.ID); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("cancel = %v, want unsent", err)
	}
	if state := recordOf(t, config, draft.ID).State; state != outboxQueued {
		t.Fatalf("state = %s, want queued", state)
	}
	clearFaults()
	if err := cancelDraft(t, instance, config, draft.ID); err != nil {
		t.Fatalf("second cancel = %v", err)
	}
	assertDraftReadable(t, instance, config, draft.ID)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertNoSend(t, fake)
}

func TestCancelWhenTheDraftWriteFailsReturnsItAtTheNextPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	failWhere(t, onFile("write", draftFile(draft.ID)))
	var pending returnPendingError
	if err := cancelDraft(t, instance, config, draft.ID); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	if errors.Is(pending, contracts.ErrConnectorUnsent) {
		t.Fatal("a return begun on disk must not be reported as unsent")
	}
	if state := recordOf(t, config, draft.ID).State; state != outboxReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	clearFaults()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty after the pass", states)
	}
	assertDraftReadable(t, instance, config, draft.ID)
	assertNoSend(t, fake)
}

func TestCancelWhenTheRecordRemovalFailsIsCompletedByTheNextPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	failWhere(t, onFile("remove", outboxFile(draft.ID)))
	var pending returnPendingError
	if err := cancelDraft(t, instance, config, draft.ID); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	assertDraftReadable(t, instance, config, draft.ID)
	if state := recordOf(t, config, draft.ID).State; state != outboxReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	clearFaults()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	assertNoSend(t, fake)
}

func TestAnEditAfterAFailedReturnIsKeptAndNeverSent(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	failWhere(t, onFile("write", draftFile(draft.ID)))
	if err := cancelDraft(t, instance, config, draft.ID); err == nil {
		t.Fatal("cancel with a failing draft write must report the pending return")
	}
	clearFaults()
	if _, err := runDraftOp(t, instance, config, operationDraft, map[string]string{paramID: draft.ID, paramSubject: "Corrigé"}); err != nil {
		t.Fatalf("edit after the failed return = %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty once the edit completed the return", states)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertNoSend(t, fake)
	output, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(output.Data), "Corrigé") {
		t.Fatalf("draft = %v, want the edit kept", output.Data)
	}
}

func TestAQueuedDraftCannotBeEdited(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	if _, err := runDraftOp(t, instance, config, operationDraft, map[string]string{paramID: draft.ID, paramSubject: "Trop tard"}); !errors.Is(err, ErrInOutbox) {
		t.Fatalf("edit of a queued draft = %v, want ErrInOutbox", err)
	}
}

func TestALateReturnWhoseNoticeFailsIsFinishedByTheNextPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-2*lateAfter))
	failWhere(t, onFile("write", noticesFile))
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("sync with a failing notice write must report it")
	}
	if state := recordOf(t, config, draft.ID).State; state != outboxReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	clearFaults()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	assertDraftReadable(t, instance, config, draft.ID)
	if notices := pendingNotices(t, connector, config); len(notices) == 0 {
		t.Fatal("the late notice must be raised once the return completes")
	}
	assertNoSend(t, fake)
}

func TestAQueueWhoseRecordWriteFailsIsUnsentAndKeepsTheDraft(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	failWhere(t, onFile("write", outboxFile(draft.ID)))
	if err := sendDraft(t, instance, config, draft); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want unsent", err)
	}
	clearFaults()
	assertDraftReadable(t, instance, config, draft.ID)
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
}

func TestAQueueWhoseDraftRemovalFailsRollsBackToUnsent(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	failWhere(t, onFile("remove", draftFile(draft.ID)))
	if err := sendDraft(t, instance, config, draft); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want unsent", err)
	}
	clearFaults()
	assertDraftReadable(t, instance, config, draft.ID)
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty after the rollback", states)
	}
}

func TestAQueueWhoseRollbackFailsIsNotReportedAsUnsentAndSendsOnce(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	failWhere(t, func(op, name string) bool {
		return (op == "remove" && name == draftFile(draft.ID)) || (op == "remove" && name == outboxFile(draft.ID))
	})
	err := sendDraft(t, instance, config, draft)
	if err == nil || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want a failure that is not unsent", err)
	}
	clearFaults()
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want exactly one", got)
	}
}

func TestResolvingAnUncertainSendAsDraftWhoseWriteFailsReturnsAtTheNextPass(t *testing.T) {
	uncertain := uncertainDraft(t)
	failWhere(t, onFile("write", draftFile(uncertain.id)))
	var pending returnPendingError
	if err := uncertain.resolve(resolvedDraft); !errors.As(err, &pending) {
		t.Fatalf("resolve = %v, want a pending return", err)
	}
	clearFaults()
	if err := syncOnce(uncertain.connector, uncertain.config, uncertain.fake); err != nil {
		t.Fatal(err)
	}
	if states := outboxStates(t, uncertain.instance, uncertain.config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	assertDraftReadable(t, uncertain.instance, uncertain.config, uncertain.id)
	if got := uncertain.fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want the single uncertain attempt", got)
	}
}

func TestResolvingAnUncertainSendAsSentWhoseRemovalFailsCanBeRetried(t *testing.T) {
	uncertain := uncertainDraft(t)
	failWhere(t, onFile("remove", outboxFile(uncertain.id)))
	if err := uncertain.resolve(resolvedSent); err == nil {
		t.Fatal("resolve with a failing removal must report it")
	}
	if state := recordOf(t, uncertain.config, uncertain.id).State; state != outboxUncertain {
		t.Fatalf("state = %s, want uncertain after the failed resolve", state)
	}
	clearFaults()
	if err := uncertain.resolve(resolvedSent); err != nil {
		t.Fatalf("retry resolve = %v", err)
	}
	if states := outboxStates(t, uncertain.instance, uncertain.config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
}

func TestAClaimAfterACancelThatLeftTheRecordReturningDoesNotSend(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	base := time.Now().Add(time.Minute)
	backdate(t, config, draft.ID, base)
	root := instanceRoot(config)
	store := draftStore(root)
	acct := &account{root: root, guards: newGuardTable(0)}
	guard := acct.guards.of(root)
	due, err := acct.dueOutgoing(store, guard, draft.ID, base.Add(time.Second))
	if err != nil || !due {
		t.Fatalf("dueOutgoing = %v, %v, want due", due, err)
	}
	failWhere(t, onFile("remove", outboxFile(draft.ID)))
	var pending returnPendingError
	if err := acct.cancelWith(draftStore(root), draft.ID, base.Add(-time.Second)); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	clearFaults()
	_, claimed, err := acct.claim(draftStore(root), guard, draft.ID, base.Add(time.Second))
	if err != nil || claimed {
		t.Fatalf("claim = %v, %v, want no claim on a returning record", claimed, err)
	}
}

func TestAHeldSendIsNotMarkedUncertainByAConcurrentPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	fake.held = make(chan struct{})
	fake.release = make(chan struct{})
	fake.setSendMode(sendModeHold)
	var once sync.Once
	releaseSend := func() { once.Do(func() { close(fake.release) }) }
	t.Cleanup(releaseSend)
	first := make(chan error, 1)
	go func() { first <- syncOnce(connector, config, fake) }()
	<-fake.held
	second := make(chan error, 1)
	go func() { second <- syncOnce(connector, config, fake) }()
	time.Sleep(300 * time.Millisecond)
	if state := recordOf(t, config, draft.ID).State; state != outboxSending {
		t.Fatalf("state = %s while the send is in flight, want sending", state)
	}
	releaseSend()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if state := recordOf(t, config, draft.ID).State; state != outboxSent {
		t.Fatalf("state = %s, want sent", state)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want 1", got)
	}
}

func TestAnAttachmentNameOf255BytesIsSentAndOf256IsRefused(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	name := strings.Repeat("é", 127) + "a"
	if _, err := attachTo(t, instance, config, draft.ID, name, strings.NewReader("data")); err != nil {
		t.Fatalf("attach 255 bytes = %v", err)
	}
	long := strings.Repeat("é", 127) + "ab"
	if _, err := attachTo(t, instance, config, draft.ID, long, strings.NewReader("data")); !errors.Is(err, ErrBadAttachmentName) {
		t.Fatalf("attach 256 bytes = %v, want ErrBadAttachmentName", err)
	}
	if err := sendDraft(t, instance, config, draft); err != nil {
		t.Fatal(err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want 1", got)
	}
	for _, line := range strings.Split(string(fake.sends[0]), "\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d bytes exceeds the 998 limit", len(line))
		}
	}
}

func TestAReportedDepartureErrorIsRepeatedOnlyOncePerWindow(t *testing.T) {
	guard := newGuardTable(time.Hour).of("root")
	start := time.Now()
	boom := errors.New("boom")
	if err := guard.reportDeparture(boom, start); !errors.Is(err, boom) {
		t.Fatalf("first report = %v, want the error", err)
	}
	if err := guard.reportDeparture(boom, start.Add(time.Second)); err != nil {
		t.Fatalf("repeat within the window = %v, want nil", err)
	}
	if err := guard.reportDeparture(nil, start.Add(2*time.Second)); err != nil {
		t.Fatalf("success = %v", err)
	}
	if err := guard.reportDeparture(boom, start.Add(3*time.Second)); !errors.Is(err, boom) {
		t.Fatalf("after a success = %v, want the error again", err)
	}
	other := errors.New("other")
	if err := guard.reportDeparture(other, start.Add(4*time.Second)); !errors.Is(err, other) {
		t.Fatalf("different error = %v, want it reported", err)
	}
}

func TestTheOutboxListingIsBoundedAndSaysSo(t *testing.T) {
	_, _, config, _ := outboxFixture(t)
	root := instanceRoot(config)
	store := draftStore(root)
	for i := 0; i < maxListedEntries+1; i++ {
		record := outboxRecord{ID: fmt.Sprintf("n%03d", i), State: outboxSent, Updated: time.Now().UTC()}
		if err := store.saveRecord(record); err != nil {
			t.Fatal(err)
		}
	}
	acct := &account{root: root, guards: newGuardTable(0)}
	listing, err := acct.outboxEntries()
	if err != nil {
		t.Fatal(err)
	}
	if listing.Total != maxListedEntries+1 || !listing.Truncated || len(listing.Entries) != maxListedEntries {
		t.Fatalf("listing total=%d truncated=%v entries=%d", listing.Total, listing.Truncated, len(listing.Entries))
	}
}
