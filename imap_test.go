package mail

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	imapHeaderFetch = `BODY.PEEK[HEADER.FIELDS ("SUBJECT" "FROM" "TO" "CC" "DATE" "MESSAGE-ID" "REFERENCES" "IN-REPLY-TO")]`
	rootThread      = "root@example.test"
)

type fakeIMAP struct {
	listener net.Listener
	messages []string

	mu       sync.Mutex
	conn     net.Conn
	commands []string
	token    string
}

func startFakeIMAP(t *testing.T, messages ...string) *fakeIMAP {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &fakeIMAP{listener: listener, messages: messages}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		server.closeConn(t)
	})
	go server.serve()
	return server
}

func (s *fakeIMAP) address() string {
	return s.listener.Addr().String()
}

func (s *fakeIMAP) closeConn(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return
	}
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
}

func (s *fakeIMAP) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *fakeIMAP) bearer() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *fakeIMAP) serve() {
	conn, err := s.listener.Accept()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return
	}
	reader := bufio.NewReader(conn)
	out := &imapWriter{conn: conn}
	out.line("* OK fake IMAP ready")
	for {
		line, err := reader.ReadString('\n')
		if err != nil || out.err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		tag, rest, _ := strings.Cut(line, " ")
		command, arguments, _ := strings.Cut(rest, " ")
		if !s.handle(out, reader, tag, strings.ToUpper(command), arguments) {
			return
		}
	}
}

func (s *fakeIMAP) handle(out *imapWriter, reader *bufio.Reader, tag, command, arguments string) bool {
	switch command {
	case "CAPABILITY":
		out.line("* CAPABILITY IMAP4rev1 AUTH=OAUTHBEARER SASL-IR")
		out.line(tag + " OK CAPABILITY completed")
	case "AUTHENTICATE":
		s.authenticate(out, reader, tag, arguments)
	case "EXAMINE", "SELECT":
		out.line(fmt.Sprintf("* %d EXISTS", len(s.messages)))
		out.line("* 0 RECENT")
		out.line(tag + " OK [READ-ONLY] INBOX selected")
	case "SEARCH":
		out.line("* SEARCH " + sequenceNumbers(len(s.messages)))
		out.line(tag + " OK SEARCH completed")
	case "FETCH":
		s.fetch(out, tag, arguments)
	case "LOGOUT":
		out.line("* BYE logging out")
		out.line(tag + " OK LOGOUT completed")
		return false
	default:
		out.line(tag + " BAD unknown command")
	}
	return true
}

func (s *fakeIMAP) authenticate(out *imapWriter, reader *bufio.Reader, tag, arguments string) {
	mechanism, initial, _ := strings.Cut(arguments, " ")
	if initial == "" {
		out.line("+ ")
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		initial = strings.TrimRight(line, "\r\n")
	}
	decoded, err := base64.StdEncoding.DecodeString(initial)
	if err != nil || !strings.EqualFold(mechanism, "OAUTHBEARER") || !strings.Contains(string(decoded), "auth=Bearer ") {
		out.line(tag + " NO authentication refused")
		return
	}
	_, token, _ := strings.Cut(string(decoded), "auth=Bearer ")
	s.mu.Lock()
	s.token = strings.TrimSuffix(token, "\x01\x01")
	s.mu.Unlock()
	out.line(tag + " OK AUTHENTICATE completed")
}

func (s *fakeIMAP) fetch(out *imapWriter, tag, arguments string) {
	set, items, _ := strings.Cut(arguments, " ")
	headersOnly := strings.Contains(items, "HEADER.FIELDS")
	for _, number := range parseSequence(set) {
		payload := s.messages[number-1]
		if headersOnly {
			payload = headerBlock(payload)
		}
		out.line(fmt.Sprintf("* %d FETCH (BODY[] {%d}", number, len(payload)))
		out.raw(payload)
		out.line(")")
	}
	out.line(tag + " OK FETCH completed")
}

type imapWriter struct {
	conn net.Conn
	err  error
}

func (w *imapWriter) line(text string) {
	w.raw(text + "\r\n")
}

func (w *imapWriter) raw(text string) {
	if w.err == nil {
		_, w.err = fmt.Fprint(w.conn, text)
	}
}

func headerBlock(raw string) string {
	header, _, _ := strings.Cut(raw, "\r\n\r\n")
	return header + "\r\n\r\n"
}

func sequenceNumbers(count int) string {
	numbers := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		numbers = append(numbers, strconv.Itoa(i))
	}
	return strings.Join(numbers, " ")
}

func parseSequence(set string) []int {
	var numbers []int
	for _, part := range strings.Split(set, ",") {
		low, high, isRange := strings.Cut(part, ":")
		from, err := strconv.Atoi(low)
		if err != nil {
			continue
		}
		to := from
		if isRange {
			to, err = strconv.Atoi(high)
			if err != nil {
				continue
			}
		}
		for n := from; n <= to; n++ {
			numbers = append(numbers, n)
		}
	}
	return numbers
}

func plainDialer(ctx context.Context, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", address)
}

func refusingDialer(t *testing.T) dialer {
	t.Helper()
	return func(context.Context, string) (net.Conn, error) {
		t.Error("the IMAP server must not be dialled for this query")
		return nil, errors.New("dial refused by the test")
	}
}

func imapMessage(id, references, inReplyTo, subject, from, to, date, body string) string {
	lines := []string{
		"Message-Id: " + id,
		"Subject: " + subject,
		"From: " + from,
		"To: " + to,
		"Date: " + date,
	}
	if references != "" {
		lines = append(lines, "References: "+references)
	}
	if inReplyTo != "" {
		lines = append(lines, "In-Reply-To: "+inReplyTo)
	}
	return strings.Join(lines, "\r\n") + "\r\n\r\n" + body
}

func imapSettings(address string, extra map[string]string) contracts.ConnectorConfig {
	settings := map[string]string{settingIMAPHost: address, settingIMAPUser: "op@example.test"}
	for key, value := range extra {
		settings[key] = value
	}
	return contracts.ConnectorConfig{Settings: contracts.PluginConfig{Settings: settings}}
}

func imapQuery() contracts.MailSearchQuery {
	return contracts.MailSearchQuery{
		Participants: []string{"ana@example.test"},
		Subject:      "point budget",
		From:         time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		To:           time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		Limit:        5,
	}
}

func threadedMessages() []string {
	return []string{
		imapMessage("<m1@example.test>", "<root@example.test>", "", "Point budget", "ana@example.test", "op@example.test", "Tue, 1 Dec 2026 09:00:00 +0000", "corps secret un"),
		imapMessage("<m2@example.test>", "<root@example.test> <m1@example.test>", "<m1@example.test>", "Re: Point budget", "op@example.test", "ana@example.test", "Wed, 2 Dec 2026 09:00:00 +0000", "corps secret deux"),
		imapMessage("<m3@example.test>", "", "", "Point budget", "ana@example.test", "op@example.test", "Thu, 3 Dec 2026 09:00:00 +0000", "corps secret trois"),
	}
}

func TestIMAPSearchFetchesHeadersWithPeekOnly(t *testing.T) {
	server := startFakeIMAP(t, threadedMessages()...)
	searcher := imapSearch{dial: plainDialer}

	found, err := searcher.SearchMailMetadata(context.Background(), imapSettings(server.address(), nil), tokenSecrets{token: "access-1"}, imapQuery())
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 {
		t.Fatalf("found %d mails, want 3", len(found))
	}
	if server.bearer() != "access-1" {
		t.Errorf("the OAUTHBEARER token = %q, want access-1", server.bearer())
	}
	fetches := 0
	for _, command := range server.recorded() {
		if strings.Contains(command, " FETCH ") {
			fetches++
			if !strings.Contains(command, imapHeaderFetch) {
				t.Errorf("fetch %q must ask for %s only", command, imapHeaderFetch)
			}
		}
		if strings.Contains(command, "RFC822") || strings.Contains(command, "BODY[") {
			t.Errorf("command %q reads the body", command)
		}
	}
	if fetches == 0 {
		t.Fatal("no FETCH was sent")
	}
}

func TestIMAPSearchReadsTheInboxReadOnly(t *testing.T) {
	server := startFakeIMAP(t, threadedMessages()...)
	searcher := imapSearch{dial: plainDialer}

	if _, err := searcher.SearchMailMetadata(context.Background(), imapSettings(server.address(), nil), tokenSecrets{token: "access-1"}, imapQuery()); err != nil {
		t.Fatal(err)
	}
	for _, command := range server.recorded() {
		if strings.Contains(command, "SELECT INBOX") {
			t.Errorf("command %q opens the mailbox read-write", command)
		}
	}
}

func TestIMAPSearchBuildsCriteriaFromTheQuery(t *testing.T) {
	server := startFakeIMAP(t, threadedMessages()...)
	searcher := imapSearch{dial: plainDialer}

	if _, err := searcher.SearchMailMetadata(context.Background(), imapSettings(server.address(), nil), tokenSecrets{token: "access-1"}, imapQuery()); err != nil {
		t.Fatal(err)
	}
	var search string
	for _, command := range server.recorded() {
		if strings.Contains(command, " SEARCH ") {
			search = command
		}
	}
	for _, want := range []string{`SINCE "1-Dec-2026"`, `BEFORE "10-Dec-2026"`, `SUBJECT "point budget"`, `FROM "ana@example.test"`, `TO "ana@example.test"`, `CC "ana@example.test"`} {
		if !strings.Contains(search, want) {
			t.Errorf("search %q lacks %q", search, want)
		}
	}
}

func TestIMAPSearchKeepsTheNewestUpToTheLimit(t *testing.T) {
	server := startFakeIMAP(t, threadedMessages()...)
	searcher := imapSearch{dial: plainDialer}
	query := imapQuery()
	query.Limit = 2

	found, err := searcher.SearchMailMetadata(context.Background(), imapSettings(server.address(), nil), tokenSecrets{token: "access-1"}, query)
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]bool)
	for _, mail := range found {
		ids[mail.ID] = true
	}
	if len(found) != 2 || !ids["<m3@example.test>"] || !ids["<m2@example.test>"] {
		t.Fatalf("found %+v, want the two newest mails", found)
	}
}

func TestIMAPSearchFiltersThreadAndExcludedDomains(t *testing.T) {
	messages := append(threadedMessages(), imapMessage("<m4@example.test>", "<root@example.test>", "", "Point budget", "ana@bank.example", "op@example.test", "Fri, 4 Dec 2026 09:00:00 +0000", ""))
	server := startFakeIMAP(t, messages...)
	searcher := imapSearch{dial: plainDialer}
	query := imapQuery()
	query.Thread = rootThread
	config := imapSettings(server.address(), map[string]string{settingExclude: "bank.example"})

	found, err := searcher.SearchMailMetadata(context.Background(), config, tokenSecrets{token: "access-1"}, query)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 {
		t.Fatalf("found %d mails, want the two of the thread: %+v", len(found), found)
	}
	for _, mail := range found {
		if mail.Thread != rootThread {
			t.Errorf("mail %s has thread %q, want %s", mail.ID, mail.Thread, rootThread)
		}
	}
}

func TestIMAPSearchRefusesBeforeDialling(t *testing.T) {
	cases := map[string]struct {
		config contracts.ConnectorConfig
		query  func(contracts.MailSearchQuery) contracts.MailSearchQuery
		want   error
	}{
		"no host": {
			config: contracts.ConnectorConfig{Settings: contracts.PluginConfig{Settings: map[string]string{settingIMAPUser: "op@example.test"}}},
			query:  func(q contracts.MailSearchQuery) contracts.MailSearchQuery { return q },
			want:   errIMAPSettings,
		},
		"no user": {
			config: contracts.ConnectorConfig{Settings: contracts.PluginConfig{Settings: map[string]string{settingIMAPHost: "127.0.0.1:1"}}},
			query:  func(q contracts.MailSearchQuery) contracts.MailSearchQuery { return q },
			want:   errIMAPSettings,
		},
		"no participant": {
			config: imapSettings("127.0.0.1:1", nil),
			query: func(q contracts.MailSearchQuery) contracts.MailSearchQuery {
				q.Participants = nil
				return q
			},
			want: ErrSearchParticipant,
		},
		"participant not an address": {
			config: imapSettings("127.0.0.1:1", nil),
			query: func(q contracts.MailSearchQuery) contracts.MailSearchQuery {
				q.Participants = []string{"Ana <ana@example.test>"}
				return q
			},
			want: ErrSearchParticipant,
		},
		"no subject": {
			config: imapSettings("127.0.0.1:1", nil),
			query: func(q contracts.MailSearchQuery) contracts.MailSearchQuery {
				q.Subject = ""
				return q
			},
			want: contracts.ErrMailSearchSubject,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			searcher := imapSearch{dial: refusingDialer(t)}
			_, err := searcher.SearchMailMetadata(context.Background(), tc.config, tokenSecrets{token: "access-1"}, tc.query(imapQuery()))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestHeaderMetadataTakesTheThreadFromReferencesThenInReplyTo(t *testing.T) {
	cases := map[string]struct {
		references, inReplyTo, want string
	}{
		"references first": {references: "<root@example.test> <m1@example.test>", inReplyTo: "<m1@example.test>", want: rootThread},
		"in-reply-to":      {inReplyTo: "<m1@example.test>", want: "m1@example.test"},
		"own identifier":   {want: "m9@example.test"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw := imapMessage("<m9@example.test>", tc.references, tc.inReplyTo, "Point", "ana@example.test", "op@example.test", "Tue, 1 Dec 2026 09:00:00 +0000", "")
			metadata, ok, err := headerMetadata([]byte(headerBlock(raw)))
			if err != nil || !ok {
				t.Fatalf("headerMetadata() ok=%v err=%v", ok, err)
			}
			if metadata.Thread != tc.want {
				t.Errorf("thread = %q, want %q", metadata.Thread, tc.want)
			}
		})
	}
}
