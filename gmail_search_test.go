package mail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/mailapi"
)

type searchServer struct {
	t           *testing.T
	token       string
	messages    map[string]rawMessage
	order       []string
	query       atomic.Pointer[string]
	reads       atomic.Int32
	notMetadata atomic.Int32
}

func (s *searchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.URL.Path == "/messages" {
		criteria := r.URL.Query().Get("q")
		s.query.Store(&criteria)
		var page idPage
		for _, id := range s.order {
			page.Messages = append(page.Messages, messageRef{ID: id})
		}
		writeJSON(w, page)
		return
	}
	identifier := strings.TrimPrefix(r.URL.Path, "/messages/")
	if r.URL.Query().Get("format") != "metadata" {
		s.notMetadata.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.reads.Add(1)
	message, ok := s.messages[identifier]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeJSON(w, message)
}

func metadataMessage(id, thread, from, to, subject string, when time.Time) rawMessage {
	return rawMessage{
		ID:           id,
		ThreadID:     thread,
		InternalDate: strconv.FormatInt(when.UnixMilli(), 10),
		Snippet:      "corps secret",
		Payload: messagePart{
			Headers: []header{{Name: "From", Value: from}, {Name: "To", Value: to}, {Name: "Subject", Value: subject}},
			Parts:   []messagePart{{MimeType: "text/plain", Body: partBody{Data: "Y29ycHMgc2VjcmV0"}}},
		},
	}
}

func searchFixture(t *testing.T) (*searchServer, metadataSearch) {
	t.Helper()
	when := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	server := &searchServer{t: t, token: "access-1", messages: map[string]rawMessage{
		"m1": metadataMessage("m1", "t1", "Ana <ana@example.test>", "op@example.test", "Re: Point budget", when),
		"m2": metadataMessage("m2", "t2", "Ana <ana@example.test>", "op@example.test", "Point budget", when.Add(time.Hour)),
		"m3": metadataMessage("m3", "t3", "Banque <ceo@bank.example>", "op@example.test", "Point budget", when.Add(2*time.Hour)),
	}, order: []string{"m1", "m2", "m3"}}
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	searcher := newMetadataSearch(httpServer.URL, httpServer.Client(), defaultBackoff)
	return server, searcher
}

func searchQuery(thread string, limit int) mailapi.MailSearchQuery {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return mailapi.MailSearchQuery{
		Participants: []string{"ana@example.test", "op@example.test"},
		Subject:      "point budget",
		From:         from,
		To:           from.Add(14 * 24 * time.Hour),
		Thread:       thread,
		Limit:        limit,
	}
}

func TestSearchReturnsHeaderMetadataOnlyAndNeverFetchesBodies(t *testing.T) {
	server, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	found, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), searchQuery("", 10))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 {
		t.Fatalf("found %d mails, want 3", len(found))
	}
	if found[0].From != "ana@example.test" || found[0].Subject != "Re: Point budget" || found[0].Thread != "t1" {
		t.Fatalf("first metadata = %+v", found[0])
	}
	if len(found[0].Recipients) != 1 || found[0].Recipients[0] != "op@example.test" {
		t.Fatalf("recipients = %v", found[0].Recipients)
	}
	if server.notMetadata.Load() != 0 {
		t.Fatalf("the search read %d messages without format=metadata, want none", server.notMetadata.Load())
	}
	raw, err := json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("the metadata carries body text: %s", raw)
	}
}

func TestSearchBuildsCriteriaFromTheQuery(t *testing.T) {
	server, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	if _, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), searchQuery("", 10)); err != nil {
		t.Fatal(err)
	}
	criteria := *server.query.Load()
	for _, want := range []string{`subject:"point budget"`, "after:", "before:", "{from:ana@example.test to:ana@example.test cc:ana@example.test from:op@example.test to:op@example.test cc:op@example.test}"} {
		if !strings.Contains(criteria, want) {
			t.Errorf("criteria %q lacks %q", criteria, want)
		}
	}
}

func TestSearchRefusesParticipantsThatAreNotAddresses(t *testing.T) {
	server, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	for _, bad := range []string{"", "ana", "Ana <ana@example.test>", "ana@example.test OR x@example.test", "x}ana@example.test", "{ana@example.test", "x|ana@example.test"} {
		query := searchQuery("", 10)
		query.Participants = []string{"op@example.test", bad}
		_, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), query)
		if !errors.Is(err, ErrSearchParticipant) {
			t.Errorf("participant %q: err = %v, want ErrSearchParticipant", bad, err)
		}
	}
	query := searchQuery("", 10)
	query.Participants = nil
	if _, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), query); !errors.Is(err, mailapi.ErrMailSearchParticipants) {
		t.Errorf("no participant: err = %v, want ErrMailSearchParticipants", err)
	}
	if server.reads.Load() != 0 || server.query.Load() != nil {
		t.Fatal("a refused search must not call the mailbox")
	}
}

func TestSearchKeepsOnlyTheRequestedThread(t *testing.T) {
	_, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	found, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), searchQuery("t2", 10))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != "m2" {
		t.Fatalf("found = %+v, want only m2", found)
	}
}

func TestSearchStopsAtTheRequestedLimit(t *testing.T) {
	server, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	found, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), searchQuery("", 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || server.reads.Load() != 2 {
		t.Fatalf("found %d and read %d messages, want 2 and 2", len(found), server.reads.Load())
	}
}

func TestSearchDropsExcludedDomains(t *testing.T) {
	_, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}}}
	found, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), searchQuery("", 10))
	if err != nil {
		t.Fatal(err)
	}
	for _, mail := range found {
		if mail.From == "ceo@bank.example" {
			t.Fatal("an excluded sender reached the result")
		}
	}
}

func TestSearchRefusesAnInvalidQueryBeforeAnyCall(t *testing.T) {
	server, searcher := searchFixture(t)
	config := contracts.ConnectorConfig{}
	query := searchQuery("", 0)
	if _, err := searcher.bind(config, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), query); !errors.Is(err, mailapi.ErrMailSearchLimit) {
		t.Fatalf("err = %v, want ErrMailSearchLimit", err)
	}
	if server.query.Load() != nil {
		t.Fatal("an invalid query must not call the mailbox")
	}
}

func TestSearchServesWorkspaceAccountsThroughTheGmailPath(t *testing.T) {
	when := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	server := &searchServer{t: t, token: "access-1", messages: map[string]rawMessage{
		"w1": metadataMessage("w1", "tw1", "Ana <ana@workspace.example>", "op@workspace.example", "Point budget", when),
	}, order: []string{"w1"}}
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	searcher := newMetadataSearch(httpServer.URL, httpServer.Client(), defaultBackoff)
	query := searchQuery("", 10)
	query.Participants = []string{"ana@workspace.example", "op@workspace.example"}

	found, err := searcher.bind(contracts.ConnectorConfig{}, tokenSecrets{token: "access-1"}).SearchMailMetadata(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].From != "ana@workspace.example" || found[0].Thread != "tw1" {
		t.Fatalf("found %+v, want the Workspace mail", found)
	}
	if got := server.query.Load(); got == nil || !strings.Contains(*got, "from:ana@workspace.example") {
		t.Fatalf("query = %v, want the Workspace participant in the Gmail search", got)
	}
	if server.notMetadata.Load() != 0 {
		t.Fatalf("the search read %d messages without format=metadata, want none", server.notMetadata.Load())
	}
}

func TestConnectorOffersTheMailSearchThroughItsPeerHook(t *testing.T) {
	server, _ := searchFixture(t)
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	connector := newConnector(httpServer.Client(), httpServer.Client(), httpServer.URL, defaultBackoff, 0)

	value, err := connector.Peer(context.Background(), contracts.ConnectorConfig{}, tokenSecrets{token: "access-1"})
	if err != nil {
		t.Fatal(err)
	}
	searching, ok := value.(mailapi.MetadataSearcher)
	if !ok {
		t.Fatalf("the connector's peer value %T must answer mail searches", value)
	}
	found, err := searching.SearchMailMetadata(context.Background(), searchQuery("", 10))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("the connector's search found no mail, want the fixture's metadata")
	}
	if server.notMetadata.Load() != 0 {
		t.Fatalf("the connector's search read %d messages without format=metadata, want none", server.notMetadata.Load())
	}
}
