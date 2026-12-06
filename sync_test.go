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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type fakeGmail struct {
	mu        sync.Mutex
	token     string
	labels    []label
	messages  []rawMessage
	failPath  string
	failCode  int
	fullFetch []string
}

func (f *fakeGmail) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.failPath != "" && strings.HasPrefix(r.URL.Path, f.failPath) {
		w.WriteHeader(f.failCode)
		return
	}
	switch {
	case r.URL.Path == "/users/me/labels":
		writeJSON(w, map[string]any{"labels": f.labels})
	case r.URL.Path == "/users/me/messages":
		f.writeIDs(w, r)
	case strings.HasPrefix(r.URL.Path, "/users/me/messages/"):
		f.writeMessage(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeGmail) writeIDs(w http.ResponseWriter, r *http.Request) {
	const perPage = 2
	start := 0
	if token := r.URL.Query().Get("pageToken"); token != "" {
		parsed, err := strconv.Atoi(token)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		start = parsed
	}
	end := min(start+perPage, len(f.messages))
	var entries []map[string]string
	for index := range f.messages[start:end] {
		entries = append(entries, map[string]string{"id": f.messages[start+index].ID})
	}
	answer := map[string]any{"messages": entries}
	if end < len(f.messages) {
		answer["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, answer)
}

func (f *fakeGmail) writeMessage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/users/me/messages/")
	for index := range f.messages {
		if f.messages[index].ID != id {
			continue
		}
		if r.URL.Query().Get("format") == "full" {
			f.fullFetch = append(f.fullFetch, id)
		}
		writeJSON(w, f.messages[index])
		return
	}
	w.WriteHeader(http.StatusNotFound)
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
			Headers: []header{{Name: "From", Value: from}, {Name: "To", Value: "me@example.test"}, {Name: "Subject", Value: subject}},
			Parts: []messagePart{{
				MimeType: "text/plain",
				Body:     partBody{Data: base64.RawURLEncoding.EncodeToString([]byte(body))},
			}},
		},
	}
}

func syncedMailbox(t *testing.T, fake *fakeGmail) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	connector := testConnector(server.URL+"/users/me", server.Client())
	config := contracts.ConnectorConfig{
		Instance: mustName(t, "work"), Kind: kindGmail, Dir: t.TempDir(),
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}},
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance, connector, config
}

func testMailbox(t *testing.T) (*fakeGmail, *contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	when := time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
	fake := &fakeGmail{
		token: "access-1",
		labels: []label{
			{ID: "INBOX", Name: "INBOX", Type: "system"},
			{ID: "UNREAD", Name: "UNREAD", Type: "system"},
			{ID: "Label_1", Name: "Projets", Type: "user"},
		},
		messages: []rawMessage{
			gmailMessage("0a1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", "UNREAD"}, when),
			gmailMessage("0b2", "Ceo <ceo@bank.example>", "Virement", "Secret", []string{"INBOX"}, when.Add(-time.Hour)),
			gmailMessage("0c3", "X <x@Sub.Bank.Example>", "Relevé", "Secret", []string{"INBOX"}, when.Add(-2*time.Hour)),
			gmailMessage("0d4", "Friend <friend@mail.example>", "Plan", "On se voit", []string{"Label_1"}, when.Add(-3*time.Hour)),
		},
	}
	instance, connector, config := syncedMailbox(t, fake)
	return fake, instance, connector, config
}

func TestTheSyncKeepsOnlyTheMessagesOutsideTheExcludedDomains(t *testing.T) {
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	for _, id := range fake.fullFetch {
		if id == "0b2" || id == "0c3" {
			t.Errorf("the excluded message %s was fetched in full", id)
		}
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	summaries := decoded[[]summary](t, output.Data)
	if len(summaries) != 2 || summaries[0].ID != "0a1" || summaries[1].ID != "0d4" {
		t.Fatalf("listing = %+v, want 0a1 then 0d4", summaries)
	}
	if !summaries[0].Unread || summaries[1].Unread {
		t.Errorf("unread markers = %v, %v, want true then false", summaries[0].Unread, summaries[1].Unread)
	}
}

func TestAnExcludedMessageCannotBeReadEvenWhenItIsStored(t *testing.T) {
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	stored := store{root: filepath.Join(config.Dir, config.Instance.String())}
	if err := stored.saveMessage(Message{ID: "0e5", From: "x@bank.example", Date: time.Now()}); err != nil {
		t.Fatal(err)
	}
	call := contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramID: "0e5"}}
	if _, err := instance.Run(context.Background(), operationRead, call); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("read of an excluded message = %v, want ErrNoMessage", err)
	}
	if _, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance}); err != nil {
		t.Fatal(err)
	}
}

func TestTheListingFiltersByLabelAndReadsABodyAndLabels(t *testing.T) {
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	filtered, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramLabel: "projets"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, filtered.Data); len(got) != 1 || got[0].ID != "0d4" {
		t.Fatalf("label filter = %+v, want only 0d4", got)
	}
	read, err := instance.Run(context.Background(), operationRead, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramID: "0a1"}})
	if err != nil {
		t.Fatal(err)
	}
	if message := decoded[fullMessage](t, read.Data); message.Body != "Il arrive demain" || message.Subject != "Colis" {
		t.Fatalf("read = %+v", message)
	}
	labels, err := instance.Run(context.Background(), operationLabels, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]label](t, labels.Data); len(got) != 3 {
		t.Fatalf("labels = %+v, want 3", got)
	}
}

func TestAListingCutAtItsLimitSaysSo(t *testing.T) {
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	stored := store{root: filepath.Join(config.Dir, config.Instance.String())}
	for index := range ListMessages + 1 {
		id := fmt.Sprintf("%x", 0x1000+index)
		if err := stored.saveMessage(Message{ID: id, From: "a@shop.example", Date: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := stored.writeIndex(); err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, output.Data); len(got) != ListMessages || !decoded[listing](t, output.Meta).Truncated {
		t.Fatalf("listing holds %d and truncated = %v, want %d and true", len(got), decoded[listing](t, output.Meta).Truncated, ListMessages)
	}
}

func TestAFailedSyncRemovesNothingAlreadyKept(t *testing.T) {
	fake, instance, connector, config := testMailbox(t)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.failPath, fake.failCode = "/users/me/messages/", http.StatusInternalServerError
	fake.mu.Unlock()
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err == nil {
		t.Fatal("Sync against a failing Gmail returned no error")
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, output.Data); len(got) != 2 {
		t.Fatalf("after a failed sync the listing holds %d messages, want the 2 kept", len(got))
	}
}

func TestAStaleSignInIsReportedAsSignInExpired(t *testing.T) {
	_, _, connector, config := testMailbox(t)
	err := connector.Sync(context.Background(), config, tokenSecrets{token: "revoked"})
	if !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("Sync with a revoked token = %v, want ErrSignInExpired", err)
	}
}

func TestAnAnswerAboveTheReadLimitIsRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte(strings.Repeat(" ", maxResponseBytes+1))); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "t"}
	if _, err := client.labels(context.Background()); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("labels = %v, want ErrResponseTooLarge", err)
	}
}

func TestANonSuccessAnswerIsAnAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "t"}
	_, err := client.labels(context.Background())
	var failure *apiError
	if !errors.As(err, &failure) || failure.code != http.StatusForbidden {
		t.Fatalf("labels = %v, want an apiError with status 403", err)
	}
}
