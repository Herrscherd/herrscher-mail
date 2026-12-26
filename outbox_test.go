package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	sendModeAccept = ""
	sendModeRefuse = "refuse"
	sendModeFail   = "fail"
	sendModeCut    = "cut"
	sendModeHold   = "hold"
)

func (f *fakeGmail) serveSend(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("uploadType") != "multipart" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	metadata, err := reader.NextPart()
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var fields struct {
		ThreadID string `json:"threadId"`
	}
	if err = json.NewDecoder(metadata).Decode(&fields); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	media, err := reader.NextPart()
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(media)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.sends = append(f.sends, raw)
	f.threads = append(f.threads, fields.ThreadID)
	switch f.sendMode {
	case sendModeRefuse:
		w.WriteHeader(http.StatusBadRequest)
	case sendModeFail:
		w.WriteHeader(http.StatusInternalServerError)
	case sendModeCut:
		panic(http.ErrAbortHandler)
	case sendModeHold:
		f.mu.Unlock()
		f.held <- struct{}{}
		<-f.release
		f.mu.Lock()
		writeJSON(w, map[string]any{"id": "sent-1"})
	default:
		writeJSON(w, map[string]any{"id": "sent-1"})
	}
}

func (f *fakeGmail) sendAttempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sends)
}

func (f *fakeGmail) setSendMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendMode = mode
}

func outboxFixture(t *testing.T) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	return mailboxWith(t, newFakeGmail())
}

func queuedDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig) mailbox.Draft {
	t.Helper()
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps du message",
	})
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, instance, config, operationSend, values); err != nil {
		t.Fatalf("send = %v", err)
	}
	return draft
}

func backdate(t *testing.T, config contracts.ConnectorConfig, identifier string, departs time.Time) {
	t.Helper()
	store := draftStore(instanceRoot(config))
	record, err := store.Outgoing(identifier)
	if err != nil {
		t.Fatal(err)
	}
	record.Departs = departs
	if err := store.SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
}

func outboxFile(identifier string) string {
	return filepath.Join("outbox", identifier+".json")
}

func recordOf(t *testing.T, config contracts.ConnectorConfig, identifier string) mailbox.Outgoing {
	t.Helper()
	record, err := draftStore(instanceRoot(config)).Outgoing(identifier)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func outboxStates(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig) map[string]string {
	t.Helper()
	output, err := instance.Run(context.Background(), operationOutbox, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramMailbox: "INBOX"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(output.Data)
	if err != nil {
		t.Fatal(err)
	}
	var listing mailbox.OutgoingListing
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	states := make(map[string]string)
	for _, entry := range listing.Entries {
		states[entry.ID] = string(entry.State)
	}
	return states
}

func runSend(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) error {
	t.Helper()
	_, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: id})
	return err
}

func TestSendQueuesTheDraftAndCancelBringsItBack(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); !errors.Is(err, ErrNoDraft) {
		t.Fatalf("a queued draft is still readable as a draft: %v", err)
	}
	if states := outboxStates(t, instance, config); states[draft.ID] != string(mailbox.OutgoingQueued) {
		t.Fatalf("outbox = %v, want %s queued", states, draft.ID)
	}
	if _, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("a cancelled draft is gone: %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox after cancel = %v, want empty", states)
	}
}

func TestAMessageLeavesOnceAfterItsWindowAndKeepsNoContent(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want exactly one", got)
	}
	record := recordOf(t, config, draft.ID)
	if record.State != mailbox.OutgoingSent || record.Draft.Body != "" || record.Draft.Subject != "" {
		t.Errorf("sent record = %+v, want sent without its content", record)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(draft.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the attachments of a sent message are kept: %v", err)
	}
}

func TestTwoConcurrentPassesSendTheMessageOnce(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	var group sync.WaitGroup
	results := make([]error, 2)
	for index := range results {
		group.Go(func() {
			results[index] = syncOnce(connector, config, fake)
		})
	}
	group.Wait()
	if err := errors.Join(results...); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want exactly one", got)
	}
}

func TestCancelAfterTheWindowIsRefusedAndTheMessageLeaves(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	_, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: draft.ID})
	if !errors.Is(err, ErrCancelTooLate) {
		t.Fatalf("cancel after the window = %v, want ErrCancelTooLate", err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want one", got)
	}
}

func TestACancelInsideTheWindowStopsTheMessage(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	if _, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none after a cancel", got)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the cancelled draft is not back in drafts: %v", err)
	}
}

func TestALostResponseIsUncertainAndNeverReplayed(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	fake.setSendMode(sendModeCut)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want one attempt and no replay", got)
	}
	if record := recordOf(t, config, draft.ID); record.State != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain", record.State)
	}
	notices := pendingNotices(t, connector, config)
	want := "uncertain:" + draft.ID + ":" + recordOf(t, config, draft.ID).MessageID
	if len(notices) != 1 || notices[0].ID != want {
		t.Fatalf("notices = %+v, want one uncertain notice", notices)
	}
}

func TestARefusedMessageReturnsToTheDraftWithANotice(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	fake.setSendMode(sendModeRefuse)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("a refused message is not back in the drafts: %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty after a refusal", states)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Key != keyNoticeRefused {
		t.Fatalf("notices = %+v, want one refused notice", notices)
	}
}

func TestAStoppedDaemonFoundSendingLeavesTheMessageUncertain(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	record := recordOf(t, config, draft.ID)
	record.State = mailbox.OutgoingSending
	if err := draftStore(instanceRoot(config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none for a message found sending", got)
	}
	if got := recordOf(t, config, draft.ID).State; got != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain", got)
	}
}

func TestAnExclusionAddedAfterQueueingBlocksDeparture(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	excluding := config
	excluding.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "partner.test"}}
	if err := connector.Sync(context.Background(), excluding, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none under an excluded domain", got)
	}
	if got := recordOf(t, config, draft.ID).State; got != mailbox.OutgoingBlocked {
		t.Fatalf("state = %s, want blocked", got)
	}
}

func TestALateMessageReturnsToTheDraftAndWarns(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-2*time.Hour))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none for a late message", got)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("a late message is not back in the drafts: %v", err)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Key != keyNoticeLate {
		t.Fatalf("notices = %+v, want one late notice", notices)
	}
}

func TestAnUnacceptedAlertRefusesWithItsCodesOnly(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	err := runSend(t, instance, config, draft.ID)
	var pending alertsPendingError
	if !errors.As(err, &pending) {
		t.Fatalf("send = %v, want alerts pending", err)
	}
	params := pending.MessageParams()
	if codes, ok := params["codes"].(string); !ok || codes != string(mailbox.AlertExternalRecipient) {
		t.Errorf("codes = %v, want only %s", params["codes"], mailbox.AlertExternalRecipient)
	}
	if strings.Contains(pending.Error(), "partner.test") {
		t.Errorf("the refusal names an address: %s", pending.Error())
	}
}

func TestSchedulingRefusesAnUnacceptedAlert(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps"})
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	_, err := runDraftOp(t, instance, config, operationSchedule, map[string]string{paramID: draft.ID, paramUntil: until})
	var pending alertsPendingError
	if !errors.As(err, &pending) {
		t.Fatalf("schedule = %v, want alerts pending", err)
	}
	if codes, ok := pending.MessageParams()["codes"].(string); !ok || codes != string(mailbox.AlertExternalRecipient) {
		t.Errorf("codes = %v, want only %s", codes, mailbox.AlertExternalRecipient)
	}
}

func TestAScheduledSendDepartsTenSecondsAfterItsInstant(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps"})
	instant := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	values := map[string]string{paramID: draft.ID, paramUntil: instant.Format(time.RFC3339), paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, instance, config, operationSchedule, values); err != nil {
		t.Fatalf("schedule = %v", err)
	}
	if departs := recordOf(t, config, draft.ID).Departs; !departs.Equal(instant.Add(mailbox.DepartDelay)) {
		t.Fatalf("departs = %v, want the instant %v plus %v", departs, instant, mailbox.DepartDelay)
	}
}

func TestAnUnknownAcceptedCodeIsRefused(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps"})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: "bogus"}); !errors.Is(err, ErrBadChoice) {
		t.Fatalf("send with an unknown code = %v, want ErrBadChoice", err)
	}
}

func TestSchedulingRefusesAPastDateAndHoldsAFutureOne(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "me@example.test", paramSubject: "Bonjour", paramBody: "Corps"})
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if _, err := runDraftOp(t, instance, config, operationSchedule, map[string]string{paramID: draft.ID, paramUntil: past}); !errors.Is(err, ErrScheduleNotFuture) {
		t.Fatalf("schedule in the past = %v, want ErrScheduleNotFuture", err)
	}
	future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if _, err := runDraftOp(t, instance, config, operationSchedule, map[string]string{paramID: draft.ID, paramUntil: future.Format(time.RFC3339)}); err != nil {
		t.Fatalf("schedule = %v", err)
	}
	if got := recordOf(t, config, draft.ID).Departs; !got.Equal(future.Add(mailbox.DepartDelay)) {
		t.Errorf("departs = %v, want %v", got, future.Add(mailbox.DepartDelay))
	}
}

func TestAnUnreadableOutboxFileIsLeftIntactAndReported(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	identifier := strings.Repeat("ab", draftIDBytes)
	path := filepath.Join(instanceRoot(config), outboxFile(identifier))
	if err := os.MkdirAll(filepath.Dir(path), disk.DirMode); err != nil {
		t.Fatal(err)
	}
	damaged := []byte("{not json")
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, damaged) {
		t.Fatalf("the unreadable record changed: %q, %v", raw, err)
	}
	if got := outboxStates(t, instance, config)[identifier]; got != string(mailbox.OutgoingUnreadable) {
		t.Errorf("state = %q, want unreadable", got)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Key != keyNoticeUnread {
		t.Fatalf("notices = %+v, want one unreadable notice", notices)
	}
}

func TestANoticeIsRaisedOnceUntilItIsAcknowledged(t *testing.T) {
	_, connector, config, fake := outboxFixture(t)
	store := draftStore(instanceRoot(config))
	notice := unreadableNotice("probe")
	for range 2 {
		if err := store.raiseNotice(notice); err != nil {
			t.Fatal(err)
		}
	}
	if got := pendingNotices(t, connector, config); len(got) != 1 {
		t.Fatalf("notices before ack = %+v, want one", got)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notice.ID}); err != nil {
		t.Fatal(err)
	}
	if err := store.raiseNotice(notice); err != nil {
		t.Fatal(err)
	}
	if got := pendingNotices(t, connector, config); len(got) != 0 {
		t.Fatalf("notices after ack = %+v, want none", got)
	}
}

func TestEachAttemptRaisesItsOwnNotice(t *testing.T) {
	_, connector, config, fake := outboxFixture(t)
	store := draftStore(instanceRoot(config))
	first := refusedNotice(mailbox.Outgoing{ID: "probe", MessageID: "<first@example.invalid>"})
	second := refusedNotice(mailbox.Outgoing{ID: "probe", MessageID: "<second@example.invalid>"})
	for _, notice := range []mailbox.Notice{first, second} {
		if err := store.raiseNotice(notice); err != nil {
			t.Fatal(err)
		}
	}
	if got := pendingNotices(t, connector, config); len(got) != 2 {
		t.Fatalf("notices = %+v, want one per attempt", got)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{first.ID}); err != nil {
		t.Fatal(err)
	}
	if got := pendingNotices(t, connector, config); len(got) != 1 || got[0].ID != second.ID {
		t.Fatalf("notices after acking the first = %+v, want only the second", got)
	}
}

func pendingNotices(t *testing.T, connector *contracts.Connector, config contracts.ConnectorConfig) []contracts.OperatorNotice {
	t.Helper()
	notices, err := connector.Notify(context.Background(), config, tokenSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	return notices
}

func TestTheGmailCopyCarriesItsBccHeaderAndTheSMTPCopyDoesNot(t *testing.T) {
	draft := mailbox.Draft{From: fakeAddress, To: "alice@partner.test", Bcc: "audit@partner.test", Subject: "Bonjour", Body: "Corps"}
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	withBcc, err := buildOutgoing(draft, nil, "<id@example.test>", at, true)
	if err != nil {
		t.Fatal(err)
	}
	withoutBcc, err := buildOutgoing(draft, nil, "<id@example.test>", at, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(withBcc.Data, []byte("\r\nBcc: <audit@partner.test>\r\n")) {
		t.Errorf("the Gmail copy has no Bcc header:\n%s", withBcc.Data)
	}
	if bytes.Contains(withoutBcc.Data, []byte("Bcc:")) {
		t.Errorf("the SMTP copy names a Bcc header:\n%s", withoutBcc.Data)
	}
	if !slicesContain(withoutBcc.Envelope, "audit@partner.test") || !slicesContain(withBcc.Envelope, "audit@partner.test") {
		t.Errorf("the envelope lacks the Bcc recipient: %v / %v", withBcc.Envelope, withoutBcc.Envelope)
	}
}

func TestAHeaderBreakInTheSubjectCannotInjectAHeader(t *testing.T) {
	draft := mailbox.Draft{From: fakeAddress, To: "alice@partner.test", Subject: "Bonjour\r\nBcc: spy@partner.test", Body: "Corps"}
	message, err := buildOutgoing(draft, nil, "<id@example.test>", time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(message.Data, []byte("\r\nBcc: spy")) {
		t.Errorf("a header was injected:\n%s", message.Data)
	}
}

func slicesContain(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func TestAMessageNeverConnectedStaysQueuedAndLeavesOnALaterPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	unreachable := newConnector(http.DefaultClient, http.DefaultClient, "http://127.0.0.1:1/users/me", time.Millisecond, 0)
	if err := unreachable.Sync(context.Background(), config, tokenSecrets{token: fake.token}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("sync = %v, want the unreachable forge", err)
	}
	if record := recordOf(t, config, draft.ID); record.State != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued after a connection that was never made", record.State)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none while unreachable", got)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want one on a later pass", got)
	}
}

func TestCancelOfABlockedMessageReturnsTheDraftWithItsAttachments(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	if _, err := attachTo(t, instance, config, draft.ID, "note.txt", strings.NewReader("contenu")); err != nil {
		t.Fatalf("attach = %v", err)
	}
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	excluding := config
	excluding.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "partner.test"}}
	if err := connector.Sync(context.Background(), excluding, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if got := recordOf(t, config, draft.ID).State; got != mailbox.OutgoingBlocked {
		t.Fatalf("state = %s, want blocked", got)
	}
	if _, err := runDraftOp(t, instance, config, operationCancel, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back after cancel: %v", err)
	}
	restored, err := draftStore(instanceRoot(config)).loadDraft(draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Attachments) != 1 {
		t.Fatalf("restored draft has %d attachments, want its one kept", len(restored.Attachments))
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(draft.ID), restored.Attachments[0].File)); err != nil {
		t.Fatalf("the attachment file is gone: %v", err)
	}
}

var errDirectorySync = errors.New("directory sync refused")

func failingDirectorySync() disk.Files {
	files := disk.OSFiles()
	files.SyncDirectory = func(string) error { return errDirectorySync }
	return files
}

func TestAFailedDirectorySyncIsReturnedForAQueuedRecord(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps"})
	store := newLibrary(instanceRoot(config), failingDirectorySync())
	if err := store.SaveOutgoing(mailbox.Outgoing{ID: draft.ID, State: mailbox.OutgoingQueued}); !errors.Is(err, errDirectorySync) {
		t.Fatalf("save = %v, want the sync failure", err)
	}
}

func TestAFailedDirectorySyncIsReturnedForTheSendingState(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "Corps"})
	store := newLibrary(instanceRoot(config), failingDirectorySync())
	if err := store.SaveOutgoing(mailbox.Outgoing{ID: draft.ID, State: mailbox.OutgoingSending}); !errors.Is(err, errDirectorySync) {
		t.Fatalf("save = %v, want the sync failure", err)
	}
}
