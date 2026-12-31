package mail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	fakeListPage    = 3
	fakeHistoryPage = 2
	systemTrash     = "TRASH"
	fakeAddress     = "me@example.test"
)

type fakeEvent struct {
	seq      int
	kind     string
	id       string
	labelIDs []string
}

type fakeGmail struct {
	mu            sync.Mutex
	token         string
	labels        []mailbox.Label
	order         []string
	messages      map[string]rawMessage
	events        []fakeEvent
	requests      int
	failAt        int
	expiredBefore int
	fullFetch     []string
	metadataFetch []string
	omitHistoryID bool
	unavailable   map[string]bool
	poisoned      map[string]string
	paths         []string
	failMode      failure
	modifyRefused bool
	modifyFailing int
	sends         [][]byte
	onList        func(f *fakeGmail, start int)
	threads       []string
	sendMode      string
	held          chan struct{}
	release       chan struct{}
	sendAs        []map[string]any
	sendAsFailing bool
	attachments   map[string][]byte

	attachmentStatus int
}

type failure struct {
	status int
	cut    bool
	times  int
}

func newFakeGmail() *fakeGmail {
	return &fakeGmail{token: "access-1", messages: make(map[string]rawMessage), unavailable: make(map[string]bool), poisoned: make(map[string]string), attachments: make(map[string][]byte)}
}

func (f *fakeGmail) labelsOf(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.messages[id].LabelIDs
}

func (f *fakeGmail) expireCursors() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expiredBefore = len(f.events) + 1
}

func (f *fakeGmail) expireCursorsBeforeLastChange() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expiredBefore = len(f.events)
}

func (f *fakeGmail) keepCursors() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expiredBefore = 0
}

func (f *fakeGmail) add(raw rawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages[raw.ID] = raw
	f.order = append(f.order, raw.ID)
	f.record("messageAdded", raw.ID, raw.LabelIDs)
}

func (f *fakeGmail) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forget(id)
	f.record("messageDeleted", id, nil)
}

func (f *fakeGmail) vanish(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forget(id)
}

func (f *fakeGmail) relabel(id string, labelIDs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw := f.messages[id]
	raw.LabelIDs = labelIDs
	f.messages[id] = raw
	f.record("labelAdded", id, labelIDs)
}

func (f *fakeGmail) forget(id string) {
	delete(f.messages, id)
	f.order = slices.DeleteFunc(f.order, func(other string) bool { return other == id })
}

func (f *fakeGmail) record(kind, id string, labelIDs []string) {
	f.events = append(f.events, fakeEvent{seq: len(f.events) + 1, kind: kind, id: id, labelIDs: labelIDs})
}

func (f *fakeGmail) historyID() string {
	return strconv.Itoa(len(f.events))
}

func (f *fakeGmail) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *fakeGmail) failNext(offset int) {
	f.failRequests(offset, failure{status: http.StatusForbidden, times: 1})
}

func (f *fakeGmail) failRequests(offset int, mode failure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAt = f.requests + offset
	f.failMode = mode
}

func (f *fakeGmail) refusing() bool {
	return f.failMode.times > 0 && f.requests >= f.failAt && f.requests < f.failAt+f.failMode.times
}

func (f *fakeGmail) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.paths = append(f.paths, r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/messages/send") {
		f.serveSend(w, r)
		return
	}
	if f.refusing() {
		f.refuse(w)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/users/me")
	switch {
	case path == "/profile":
		writeJSON(w, map[string]any{"historyId": f.historyID(), "emailAddress": fakeAddress})
	case path == "/labels":
		writeJSON(w, map[string]any{"labels": f.labels})
	case path == "/settings/sendAs":
		f.writeSendAs(w)
	case path == "/messages":
		f.writeList(w, r)
	case path == "/history":
		f.writeHistory(w, r)
	case path == "/messages/batchModify" && r.Method == http.MethodPost:
		f.batchModify(w, r)
	case strings.HasPrefix(path, "/messages/"):
		f.writeMessage(w, r, strings.TrimPrefix(path, "/messages/"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeGmail) writeSendAs(w http.ResponseWriter) {
	if f.sendAsFailing {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	entries := f.sendAs
	if entries == nil {
		entries = []map[string]any{{"sendAsEmail": fakeAddress, "isPrimary": true, "isDefault": true}}
	}
	writeJSON(w, map[string]any{"sendAs": entries})
}

func (f *fakeGmail) batchModify(w http.ResponseWriter, r *http.Request) {
	if f.modifyRefused {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if f.modifyFailing > 0 {
		f.modifyFailing--
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var request modifyRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, id := range request.IDs {
		if _, found := f.messages[id]; !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}
	for _, id := range request.IDs {
		raw := f.messages[id]
		raw.LabelIDs = relabeled(raw.LabelIDs, request)
		f.messages[id] = raw
		f.record("labelAdded", id, raw.LabelIDs)
	}
	w.WriteHeader(http.StatusNoContent)
}

func relabeled(labelIDs []string, request modifyRequest) []string {
	kept := slices.DeleteFunc(slices.Clone(labelIDs), func(labelID string) bool {
		return slices.Contains(request.RemoveLabelIDs, labelID)
	})
	for _, labelID := range request.AddLabelIDs {
		if !slices.Contains(kept, labelID) {
			kept = append(kept, labelID)
		}
	}
	return kept
}

func (f *fakeGmail) refuse(w http.ResponseWriter) {
	if !f.failMode.cut {
		w.WriteHeader(f.failMode.status)
		return
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if err := conn.Close(); err != nil {
		return
	}
}

func (f *fakeGmail) writeList(w http.ResponseWriter, r *http.Request) {
	includeSpamTrash := r.URL.Query().Get("includeSpamTrash") == "true"
	var visible []string
	for _, id := range f.order {
		if !includeSpamTrash && slices.Contains(f.messages[id].LabelIDs, systemTrash) {
			continue
		}
		visible = append(visible, id)
	}
	start, ok := pageStart(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.onList != nil {
		f.onList(f, start)
	}
	end := min(start+fakeListPage, len(visible))
	entries := []map[string]string{}
	for _, id := range visible[start:end] {
		entries = append(entries, map[string]string{"id": id})
	}
	answer := map[string]any{"messages": entries}
	if end < len(visible) {
		answer["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, answer)
}

func (f *fakeGmail) writeHistory(w http.ResponseWriter, r *http.Request) {
	start, err := strconv.Atoi(r.URL.Query().Get("startHistoryId"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if start < f.expiredBefore {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	offset, ok := pageStart(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var newer []fakeEvent
	for _, event := range f.events {
		if event.seq > start {
			newer = append(newer, event)
		}
	}
	end := min(offset+fakeHistoryPage, len(newer))
	var records []map[string]any
	for _, event := range newer[offset:end] {
		records = append(records, map[string]any{historyKey(event.kind): []any{
			map[string]any{"message": map[string]any{"id": event.id, "labelIds": event.labelIDs}},
		}})
	}
	answer := map[string]any{"history": records}
	if !f.omitHistoryID {
		answer["historyId"] = f.historyID()
	}
	if end < len(newer) {
		answer["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, answer)
}

func historyKey(kind string) string {
	switch kind {
	case "messageAdded":
		return "messagesAdded"
	case "messageDeleted":
		return "messagesDeleted"
	default:
		return "labelsAdded"
	}
}

func pageStart(r *http.Request) (int, bool) {
	token := r.URL.Query().Get("pageToken")
	if token == "" {
		return 0, true
	}
	start, err := strconv.Atoi(token)
	return start, err == nil
}

func (f *fakeGmail) writeMessage(w http.ResponseWriter, r *http.Request, id string) {
	if messageID, attachmentID, found := strings.Cut(id, "/attachments/"); found {
		f.writeAttachment(w, messageID, attachmentID)
		return
	}
	if f.unavailable[id] {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	raw, ok := f.messages[id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	format := r.URL.Query().Get("format")
	switch format {
	case "full":
		f.fullFetch = append(f.fullFetch, id)
	case "metadata":
		f.metadataFetch = append(f.metadataFetch, id)
		raw = onlyHeaders(raw, r.URL.Query()["metadataHeaders"])
	}
	if f.poisoned[id] == format {
		if _, err := w.Write([]byte(`{"id":`)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, raw)
}

func (f *fakeGmail) writeAttachment(w http.ResponseWriter, messageID, attachmentID string) {
	if f.attachmentStatus != 0 {
		w.WriteHeader(f.attachmentStatus)
		return
	}
	data, ok := f.attachments[messageID+"/"+attachmentID]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"size": len(data), "data": base64.RawURLEncoding.EncodeToString(data)})
}

func onlyHeaders(raw rawMessage, names []string) rawMessage {
	raw.Payload.Headers = slices.DeleteFunc(slices.Clone(raw.Payload.Headers), func(item header) bool {
		return !slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, item.Name) })
	})
	return raw
}

func (f *fakeGmail) remoteIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(func(yield func(string) bool) {
		for id := range f.messages {
			if !yield(id) {
				return
			}
		}
	})
}

func decoded[T any](t *testing.T, value any) T {
	t.Helper()
	var out T
	raw, ok := value.(jsontext.Value)
	if !ok {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		raw = encoded
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decoding the operation output: %v", err)
	}
	return out
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func gmailMessage(id, from, subject, body string, labels []string, when time.Time) rawMessage {
	return rawMessage{
		ID: id, ThreadID: "t" + id, LabelIDs: labels, Snippet: body,
		InternalDate: strconv.FormatInt(when.UnixMilli(), 10),
		Payload: messagePart{
			MimeType: "multipart/mixed",
			Headers:  []header{{Name: "From", Value: from}, {Name: "To", Value: "me@example.test"}, {Name: "Subject", Value: subject}},
			Parts: []messagePart{{
				MimeType: "text/plain",
				Body:     partBody{Data: base64.RawURLEncoding.EncodeToString([]byte(body))},
			}},
		},
	}
}

func mailboxConfig(tb testing.TB, fake *fakeGmail) (*connector.Connector, connector.Config) {
	tb.Helper()
	return mailboxConfigExcluding(tb, fake, "bank.example")
}

func mailboxConfigExcluding(tb testing.TB, fake *fakeGmail, excluded string) (*connector.Connector, connector.Config) {
	tb.Helper()
	return mailboxConfigWith(tb, fake, excluded, disk.OSFiles(), time.Now)
}

func mailboxConfigWith(tb testing.TB, fake *fakeGmail, excluded string, files disk.Files, clock func() time.Time) (*connector.Connector, connector.Config) {
	tb.Helper()
	server := httptest.NewServer(fake)
	tb.Cleanup(server.Close)
	liveConnector := newConnectorWith(files, clock, server.Client(), server.Client(), server.URL+"/users/me", time.Millisecond, 0)
	config := connector.Config{
		Instance: mustName(tb), Kind: kindGmail, Dir: tb.TempDir(),
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: excluded}},
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		tb.Fatal(err)
	}
	return liveConnector, config
}

func syncOnce(liveConnector *connector.Connector, config connector.Config, fake *fakeGmail) error {
	return liveConnector.Sync(context.Background(), config, tokenSecrets{token: fake.token})
}

func storedIDs(t *testing.T, config connector.Config) []string {
	t.Helper()
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	messages := lib.List()
	for index := range messages {
		ids = append(ids, messages[index].ID)
	}
	slices.Sort(ids)
	return ids
}

func storedMessage(t *testing.T, config connector.Config, id string) mailbox.Message {
	t.Helper()
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	message, err := lib.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func syncWhen() time.Time {
	return time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
}

func seedMessages(fake *fakeGmail, count int) []string {
	ids := make([]string, 0, count)
	for index := range count {
		id := fmt.Sprintf("%x", 0x10+index)
		fake.add(gmailMessage(id, "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX"}, syncWhen().Add(-time.Duration(index)*time.Hour)))
		ids = append(ids, id)
	}
	return ids
}

func TestTheFirstPassListsTrashAndSpamToo(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 2)
	fake.add(gmailMessage("0f0", "Shop <a@shop.example>", "Corbeille", "x", []string{systemTrash}, syncWhen()))
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, config); !slices.Contains(got, "0f0") {
		t.Fatalf("stored %v, want the trashed message too (includeSpamTrash=true)", got)
	}
}

func TestAMessageAbsentFromAListingIsRemovedOnlyByANotFoundAnswer(t *testing.T) {
	fake := newFakeGmail()
	ids := seedMessages(fake, 2)
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.vanish(ids[0])
	fake.unavailable[ids[0]] = true
	fake.expireCursors()
	passLoggingFailure(t, liveConnector, config, fake)
	if got := storedIDs(t, config); !slices.Contains(got, ids[0]) {
		t.Fatalf("stored %v: a message was removed on a server error, not on a not found answer", got)
	}
	delete(fake.unavailable, ids[0])
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, config); slices.Contains(got, ids[0]) {
		t.Fatalf("stored %v: the not found answer did not remove the message", got)
	}
}

func TestADeletionEventRemovesTheMessageLocally(t *testing.T) {
	fake := newFakeGmail()
	ids := seedMessages(fake, 2)
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.remove(ids[0])
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, config); slices.Contains(got, ids[0]) || len(got) != 1 {
		t.Fatalf("stored %v, want only %s after its messagesDeleted event", got, ids[1])
	}
}

func TestALabelEventUpdatesTheStoredFlagsFromHistory(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("0a1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", mailbox.UnreadLabel}, syncWhen()))
	ids := []string{"0a1"}
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if !storedMessage(t, config, ids[0]).Unread {
		t.Fatal("a message labelled UNREAD at first sync is not unread")
	}
	fake.relabel(ids[0], []string{"INBOX", mailbox.StarredLabel})
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	message := storedMessage(t, config, ids[0])
	if message.Unread || !message.Starred {
		t.Fatalf("after the label event message is unread=%t starred=%t, want read and starred", message.Unread, message.Starred)
	}
}

func TestASyncCappedMidListingResumesWithoutGapOrRepeat(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 250)
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := len(storedIDs(t, config)); got == 0 || got >= 250 {
		t.Fatalf("first pass stored %d messages, want a capped partial set", got)
	}
	for range 10 {
		if err := syncOnce(liveConnector, config, fake); err != nil {
			t.Fatal(err)
		}
		if slices.Equal(storedIDs(t, config), fake.remoteIDs()) {
			return
		}
	}
	if got, want := storedIDs(t, config), fake.remoteIDs(); !slices.Equal(got, want) {
		t.Fatalf("after the capped passes stored %d messages, want the %d remote ones", len(got), len(want))
	}
}

func TestAnExcludedMessageIsNeverFetchedInFull(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("0b2", "Ceo <ceo@bank.example>", "Virement", "Secret", []string{"INBOX"}, syncWhen()))
	liveConnector, config := mailboxConfig(t, fake)
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.fullFetch) != 0 {
		t.Fatalf("full fetches %v, want none for a message excluded by its metadata", fake.fullFetch)
	}
}

func TestAStaleSignInIsReportedAsSignInExpired(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 1)
	liveConnector, config := mailboxConfig(t, fake)
	fake.token = "revoked"
	err := liveConnector.Sync(context.Background(), config, tokenSecrets{token: "access-1"})
	if !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("sync with a revoked token = %v, want ErrSignInExpired", err)
	}
}

func TestAFailedGmailCallIsAKeyedRemoteStatus(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 1)
	liveConnector, config := mailboxConfig(t, fake)
	fake.failNext(1)
	err := syncOnce(liveConnector, config, fake)
	status, found := errors.AsType[*apiError](err)
	if !found || status.code != http.StatusForbidden {
		t.Fatalf("sync error = %v, want an apiError with status 403", err)
	}
	if status.MessageKey() != keyRemoteStatus {
		t.Fatalf("message key = %q, want %q", status.MessageKey(), keyRemoteStatus)
	}
}

func TestAnInterruptedFirstSyncCatchesUpAtEveryRequest(t *testing.T) {
	cuts := requestsOfFirstPass(t)
	for cut := 1; cut <= cuts; cut++ {
		t.Run(fmt.Sprintf("request %d", cut), func(t *testing.T) {
			fake, liveConnector, config := changedMailbox(t, false)
			fake.failNext(cut)
			if err := syncOnce(liveConnector, config, fake); err == nil {
				t.Fatalf("the first pass completed although request %d was refused", cut)
			}
			assertCatchesUp(t, fake, liveConnector, config)
		})
	}
}

func requestsOfFirstPass(t *testing.T) int {
	t.Helper()
	fake, liveConnector, config := changedMailbox(t, false)
	before := fake.requestCount()
	if err := syncOnce(liveConnector, config, fake); err != nil {
		t.Fatal(err)
	}
	return fake.requestCount() - before
}

func changedMailbox(t *testing.T, synced bool) (*fakeGmail, *connector.Connector, connector.Config) {
	t.Helper()
	fake := newFakeGmail()
	ids := seedMessages(fake, 7)
	liveConnector, config := mailboxConfig(t, fake)
	if synced {
		if err := syncOnce(liveConnector, config, fake); err != nil {
			t.Fatal(err)
		}
	}
	fake.remove(ids[0])
	fake.relabel(ids[1], []string{"INBOX", mailbox.StarredLabel})
	for index := range 3 {
		fake.add(gmailMessage(fmt.Sprintf("%x", 0x80+index), "Shop <a@shop.example>", "Nouveau", "x", []string{"INBOX"}, syncWhen().Add(time.Duration(index)*time.Minute)))
	}
	return fake, liveConnector, config
}

func assertCatchesUp(t *testing.T, fake *fakeGmail, liveConnector *connector.Connector, config connector.Config) {
	t.Helper()
	for range 3 {
		if err := syncOnce(liveConnector, config, fake); err != nil {
			t.Fatalf("catch-up pass: %v", err)
		}
	}
	if got, want := storedIDs(t, config), fake.remoteIDs(); !slices.Equal(got, want) {
		t.Fatalf("after the catch-up stored %v, want the remote %v", got, want)
	}
	if message := storedMessage(t, config, "11"); !message.Starred {
		t.Fatal("the relabelled message is not starred after the catch-up")
	}
}

func builtMailbox(t *testing.T, fake *fakeGmail) (*connector.Instance, *connector.Connector, connector.Config) {
	t.Helper()
	liveConnector, config := mailboxConfig(t, fake)
	instance, err := liveConnector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance, liveConnector, config
}
