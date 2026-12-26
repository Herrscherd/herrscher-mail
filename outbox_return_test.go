package mail

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const messageLineLimit = 998

var errInjected = errors.New("injected failure")

type faults struct {
	mu    sync.Mutex
	match func(op, path string) bool
}

func (f *faults) fail(match func(op, path string) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.match = match
}

func (f *faults) clear() {
	f.fail(nil)
}

func (f *faults) hit(op, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.match != nil && f.match(op, path) {
		return errInjected
	}
	return nil
}

func (f *faults) files() disk.Files {
	files := disk.OSFiles()
	files.Rename = func(oldpath, newpath string) error {
		if err := f.hit("write", newpath); err != nil {
			return err
		}
		return os.Rename(oldpath, newpath)
	}
	files.Remove = func(path string) error {
		if err := f.hit("remove", path); err != nil {
			return err
		}
		return os.Remove(path)
	}
	return files
}

func faultyFixture(t *testing.T) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail, *faults) {
	t.Helper()
	fault := &faults{}
	instance, connector, config, fake := mailboxWithFiles(t, newFakeGmail(), fault.files())
	return instance, connector, config, fake, fault
}

func onFile(op, name string) func(string, string) bool {
	return func(gotOp, path string) bool {
		return gotOp == op && strings.HasSuffix(path, name)
	}
}

func cancelDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) error {
	t.Helper()
	_, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: id})
	return err
}

func sendDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, draft mailbox.Draft) error {
	t.Helper()
	_, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)})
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
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fault.fail(onFile("write", filepath.Join("outbox", draft.ID+".json")))
	if err := cancelDraft(t, instance, config, draft.ID); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("cancel = %v, want unsent", err)
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued", state)
	}
	fault.clear()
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
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fault.fail(onFile("write", draftFile(draft.ID)))
	var pending returnPendingError
	if err := cancelDraft(t, instance, config, draft.ID); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	if errors.Is(pending, contracts.ErrConnectorUnsent) {
		t.Fatal("a return begun on disk must not be reported as unsent")
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	fault.clear()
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
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fault.fail(onFile("remove", filepath.Join("outbox", draft.ID+".json")))
	var pending returnPendingError
	if err := cancelDraft(t, instance, config, draft.ID); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	assertDraftReadable(t, instance, config, draft.ID)
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	fault.clear()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	assertNoSend(t, fake)
}

func TestAnEditAfterAFailedReturnIsKeptAndNeverSent(t *testing.T) {
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fault.fail(onFile("write", draftFile(draft.ID)))
	if err := cancelDraft(t, instance, config, draft.ID); err == nil {
		t.Fatal("cancel with a failing draft write must report the pending return")
	}
	fault.clear()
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
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-2*time.Hour))
	fault.fail(onFile("write", "notices.json"))
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("sync with a failing notice write must report it")
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingReturning {
		t.Fatalf("state = %s, want returning", state)
	}
	fault.clear()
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
	instance, _, config, _, fault := faultyFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	fault.fail(onFile("write", filepath.Join("outbox", draft.ID+".json")))
	if err := sendDraft(t, instance, config, draft); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want unsent", err)
	}
	fault.clear()
	assertDraftReadable(t, instance, config, draft.ID)
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
}

func TestAQueueWhoseDraftRemovalFailsRollsBackToUnsent(t *testing.T) {
	instance, _, config, _, fault := faultyFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	fault.fail(onFile("remove", draftFile(draft.ID)))
	if err := sendDraft(t, instance, config, draft); !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want unsent", err)
	}
	fault.clear()
	assertDraftReadable(t, instance, config, draft.ID)
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty after the rollback", states)
	}
}

func TestAQueueWhoseRollbackFailsIsNotReportedAsUnsentAndSendsOnce(t *testing.T) {
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	fault.fail(func(op, path string) bool {
		return onFile("remove", draftFile(draft.ID))(op, path) || onFile("remove", filepath.Join("outbox", draft.ID+".json"))(op, path)
	})
	err := sendDraft(t, instance, config, draft)
	if err == nil || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("send = %v, want a failure that is not unsent", err)
	}
	fault.clear()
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
	uncertain.faults.fail(onFile("write", draftFile(uncertain.id)))
	var pending returnPendingError
	if err := uncertain.resolve(resolvedDraft); !errors.As(err, &pending) {
		t.Fatalf("resolve = %v, want a pending return", err)
	}
	uncertain.faults.clear()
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
	uncertain.faults.fail(onFile("remove", filepath.Join("outbox", uncertain.id+".json")))
	if err := uncertain.resolve(resolvedSent); err == nil {
		t.Fatal("resolve with a failing removal must report it")
	}
	if state := recordOf(t, uncertain.config, uncertain.id).State; state != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain after the failed resolve", state)
	}
	uncertain.faults.clear()
	if err := uncertain.resolve(resolvedSent); err != nil {
		t.Fatalf("retry resolve = %v", err)
	}
	if states := outboxStates(t, uncertain.instance, uncertain.config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
}

func TestAClaimAfterACancelThatLeftTheRecordReturningDoesNotSend(t *testing.T) {
	instance, _, config, _, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	base := time.Now().Add(time.Minute)
	backdate(t, config, draft.ID, base)
	root := instanceRoot(config)
	acct := &account{root: root, guards: newGuardTable(0), files: fault.files()}
	store := acct.draftStore()
	guard := acct.guards.of(root)
	due, err := acct.dueOutgoing(store, guard, draft.ID, base.Add(time.Second))
	if err != nil || !due {
		t.Fatalf("dueOutgoing = %v, %v, want due", due, err)
	}
	fault.fail(onFile("remove", filepath.Join("outbox", draft.ID+".json")))
	var pending returnPendingError
	if err = acct.cancelWith(acct.draftStore(), draft.ID, base.Add(-time.Second)); !errors.As(err, &pending) {
		t.Fatalf("cancel = %v, want a pending return", err)
	}
	fault.clear()
	_, claimed, err := acct.claim(acct.draftStore(), guard, draft.ID, base.Add(time.Second))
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
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingSending {
		t.Fatalf("state = %s while the send is in flight, want sending", state)
	}
	releaseSend()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingSent {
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
		if len(line) > messageLineLimit {
			t.Fatalf("line of %d bytes exceeds the %d limit", len(line), messageLineLimit)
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
	other := errors.New("other")
	if err := guard.reportDeparture(other, start.Add(3*time.Second)); !errors.Is(err, other) {
		t.Fatalf("different error = %v, want it reported", err)
	}
	for second := range 6 {
		alternating := []error{boom, other}[second%2]
		if err := guard.reportDeparture(alternating, start.Add(time.Duration(4+second)*time.Second)); err != nil {
			t.Fatalf("alternating error within the window = %v, want nil", err)
		}
	}
	if err := guard.reportDeparture(boom, start.Add(time.Hour)); !errors.Is(err, boom) {
		t.Fatalf("after the window = %v, want the error again", err)
	}
	if err := guard.reportDeparture(other, start.Add(time.Hour)); err != nil {
		t.Fatalf("other error still within its own window = %v, want nil", err)
	}
}

func TestARepeatedDepartureFailureIsReportedOncePerWindowAndOthersStillLeave(t *testing.T) {
	instance, _, config, fake := outboxFixture(t)
	late := queuedDraft(t, instance, config)
	backdate(t, config, late.ID, time.Now().Add(-2*time.Hour))
	if err := os.WriteFile(filepath.Join(instanceRoot(config), "notices.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	guards := newGuardTable(time.Hour)
	box, err := newAccount(config, server.URL+"/users/me", server.Client(), time.Millisecond, tokenSecrets{token: fake.token}, guards, disk.OSFiles(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	guard := guards.of(box.root)
	if !guard.remoteDue(time.Now()) {
		t.Fatal("the first remote pass must be due")
	}
	if syncErr := box.sync(t.Context()); syncErr == nil {
		t.Fatal("first pass = nil, want the unreadable notices reported")
	}
	due := queuedDraft(t, instance, config)
	backdate(t, config, due.ID, time.Now().Add(-time.Second))
	if syncErr := box.sync(t.Context()); syncErr != nil {
		t.Fatalf("second pass = %v, want the repeated failure held back", syncErr)
	}
	if state := recordOf(t, config, due.ID).State; state != mailbox.OutgoingSent {
		t.Fatalf("state of the due message = %s, want sent despite the failure of the other", state)
	}
	for message, reported := range guard.departFailures {
		guard.departFailures[message] = reported.Add(-time.Hour)
	}
	if syncErr := box.sync(t.Context()); syncErr == nil {
		t.Fatal("pass after the window = nil, want the failure reported again")
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want 1", got)
	}
}

func TestAnUnreadableNoticesFileDoesNotStopTheRemotePass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	late := queuedDraft(t, instance, config)
	backdate(t, config, late.ID, time.Now().Add(-2*time.Hour))
	if err := os.WriteFile(filepath.Join(instanceRoot(config), "notices.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.add(gmailMessage("arrived", "Alice <alice@partner.test>", "Sujet", "corps", []string{"INBOX"}, syncWhen()))
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("sync = nil, want the unreadable notices reported")
	}
	if ids := storedIDs(t, config); !slices.Contains(ids, "arrived") {
		t.Fatalf("stored = %v, want the message that arrived", ids)
	}
	assertNoSend(t, fake)
}

func TestAnOperationStoppedByAPendingReturnNeverClaimsNothingChanged(t *testing.T) {
	instance, _, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fault.fail(onFile("remove", filepath.Join("outbox", draft.ID+".json")))
	if err := cancelDraft(t, instance, config, draft.ID); err == nil {
		t.Fatal("cancel with a failing record removal must report the pending return")
	}
	identified := map[string]string{paramID: draft.ID}
	attempts := map[string]func() error{
		operationDraft: func() error {
			_, err := runDraftOp(t, instance, config, operationDraft, map[string]string{paramID: draft.ID, paramSubject: "Corrigé"})
			return err
		},
		operationSend: func() error { return sendDraft(t, instance, config, draft) },
		operationAttach: func() error {
			_, err := attachTo(t, instance, config, draft.ID, "notes.txt", strings.NewReader("notes"))
			return err
		},
		operationDetach: func() error {
			_, err := runDraftOp(t, instance, config, operationDetach, map[string]string{paramID: draft.ID, paramAttachmentName: "notes.txt"})
			return err
		},
		operationDiscard: func() error {
			_, err := runDraftOp(t, instance, config, operationDiscard, identified)
			return err
		},
	}
	for name, attempt := range attempts {
		var pending returnPendingError
		if err := attempt(); !errors.As(err, &pending) || errors.Is(err, contracts.ErrConnectorUnsent) {
			t.Errorf("%s = %v, want a pending return that is not unsent", name, err)
		}
	}
	assertDraftReadable(t, instance, config, draft.ID)
	assertNoSend(t, fake)
}

func TestACancelWhoseStateReachedTheDiskNeverClaimsNothingChanged(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	box := &account{root: instanceRoot(config), guards: newGuardTable(0), files: disk.OSFiles()}
	store := newLibrary(instanceRoot(config), failingDirectorySync())
	var pending returnPendingError
	if err := box.cancelWith(store, draft.ID, time.Now()); !errors.As(err, &pending) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("cancel = %v, want a pending return that is not unsent", err)
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingReturning {
		t.Fatalf("state = %s, want returning", state)
	}
}

func TestAReturnKeepsTheDraftAlreadyOnDisk(t *testing.T) {
	store := draftStore(t.TempDir())
	held := mailbox.NewDraft("held", time.Now())
	held.Subject = "Version de l'opérateur"
	if err := store.saveDraft(held); err != nil {
		t.Fatal(err)
	}
	older := held
	older.Subject = "Version en file"
	if err := restoreDraft(store, mailbox.Outgoing{ID: held.ID, State: mailbox.OutgoingReturning, Draft: older}); err != nil {
		t.Fatal(err)
	}
	kept, err := store.loadDraft(held.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Subject != held.Subject {
		t.Fatalf("subject = %q, want the draft on disk kept", kept.Subject)
	}
}

func TestAHeaderThatCannotBeFoldedIsRefusedBeforeTheQueue(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	unbroken := strings.Repeat("a", messageLineLimit)
	for name, values := range map[string]map[string]string{
		mimetext.HeaderSubject: {paramSubject: unbroken, paramRecipients: "alice@partner.test"},
		mimetext.HeaderTo:      {paramSubject: "Bonjour", paramRecipients: unbroken + "@partner.test"},
	} {
		values[paramFrom] = fakeAddress
		values[paramBody] = "Corps"
		draft := createDraft(t, instance, config, values)
		if err := sendDraft(t, instance, config, draft); !errors.Is(err, ErrFieldTooLarge) || !errors.Is(err, contracts.ErrConnectorUnsent) {
			t.Errorf("send with an unbroken %s = %v, want ErrFieldTooLarge marked unsent", name, err)
		}
		assertDraftReadable(t, instance, config, draft.ID)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertNoSend(t, fake)
}

func TestTheOutboxListingIsBoundedAndSaysSo(t *testing.T) {
	_, _, config, _ := outboxFixture(t)
	root := instanceRoot(config)
	store := draftStore(root)
	for i := range 200 + 1 {
		record := mailbox.Outgoing{ID: fmt.Sprintf("n%03d", i), State: mailbox.OutgoingSent, Updated: time.Now().UTC()}
		if err := store.SaveOutgoing(record); err != nil {
			t.Fatal(err)
		}
	}
	acct := &account{root: root, guards: newGuardTable(0), files: disk.OSFiles()}
	listing, err := acct.outboxEntries()
	if err != nil {
		t.Fatal(err)
	}
	if listing.Total != 200+1 || !listing.Truncated || len(listing.Entries) != 200 {
		t.Fatalf("listing total=%d truncated=%v entries=%d", listing.Total, listing.Truncated, len(listing.Entries))
	}
}
