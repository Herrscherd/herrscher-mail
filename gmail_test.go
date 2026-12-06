package mail

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAThrottledGmailIsRetriedThenAnswers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		writeJSON(w, map[string]any{"labels": []label{{ID: "INBOX", Name: "INBOX"}}})
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
	found, err := client.labels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || calls.Load() != 3 {
		t.Fatalf("labels = %v after %d calls, want one label after 3 calls", found, calls.Load())
	}
}

func TestAPersistentServerErrorStopsAfterTheAttemptBound(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > maxAttempts {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
	_, err := client.labels(context.Background())
	var failure *apiError
	if !errors.As(err, &failure) || failure.code != http.StatusServiceUnavailable {
		t.Fatalf("error = %v, want an apiError with status 503", err)
	}
	if calls.Load() != maxAttempts {
		t.Fatalf("calls = %d, want %d", calls.Load(), maxAttempts)
	}
}

func TestACancelledContextStopsTheBackoffWait(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Hour}
	_, err := client.labels(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context deadline", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 before the wait", calls.Load())
	}
}

func TestARevokedTokenIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
	if _, err := client.labels(context.Background()); !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("error = %v, want ErrSignInExpired", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestTheBackoffDoublesAndStaysWithinItsCap(t *testing.T) {
	client := gmailClient{backoff: time.Second}
	cases := []struct {
		name       string
		attempt    int
		retryAfter time.Duration
		want       time.Duration
	}{
		{"first wait is the base", 1, 0, time.Second},
		{"second wait doubles", 2, 0, 2 * time.Second},
		{"retry-after longer than the backoff wins", 1, 5 * time.Second, 5 * time.Second},
		{"wait never exceeds the cap", 10, 0, 30 * time.Second},
	}
	for _, tc := range cases {
		if got := client.delay(tc.attempt, tc.retryAfter); got != tc.want {
			t.Errorf("%s: delay = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRetryAfterIsReadInWholeSeconds(t *testing.T) {
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"3", 3 * time.Second},
		{"0", 0},
		{"-1", 0},
		{"soon", 0},
		{"", 0},
	}
	for _, tc := range cases {
		response := &http.Response{Header: http.Header{}}
		response.Header.Set("Retry-After", tc.header)
		if got := retryAfterOf(response); got != tc.want {
			t.Errorf("Retry-After %q: wait = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestTheDefaultClientGivesUpAfterSixtySeconds(t *testing.T) {
	if got := defaultClient().Timeout; got != 60*time.Second {
		t.Fatalf("default client timeout = %v, want 60s", got)
	}
}

func TestAnAnswerOfExactlyTheReadLimitIsRead(t *testing.T) {
	const document = `{"labels":[]}`
	body := document + strings.Repeat(" ", maxResponseBytes-len(document))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte(body)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "t"}
	if _, err := client.labels(context.Background()); err != nil {
		t.Fatalf("labels of an answer exactly at the limit = %v, want it read", err)
	}
}

func TestAListingOfIDsStopsAtItsLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		page := 0
		if token := r.URL.Query().Get("pageToken"); token != "" {
			parsed, err := strconv.Atoi(token)
			if err != nil {
				t.Error(err)
				return
			}
			page = parsed
		}
		entries := make([]idEntry, pageSize)
		for index := range entries {
			entries[index] = idEntry{ID: strconv.Itoa(page*pageSize + index)}
		}
		writeJSON(w, idPage{Messages: entries, NextPageToken: strconv.Itoa(page + 1)})
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "t", backoff: time.Millisecond}
	ids, err := client.messageIDs(context.Background(), 2*pageSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2*pageSize || calls.Load() != 2 {
		t.Fatalf("ids = %d after %d calls, want %d after 2 calls", len(ids), calls.Load(), 2*pageSize)
	}
}

func TestTheDateOfAMessageIsItsInternalDate(t *testing.T) {
	want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := (rawMessage{InternalDate: "1767225600000"}).date(); !got.Equal(want) {
		t.Fatalf("date = %v, want %v", got, want)
	}
	if got := (rawMessage{InternalDate: "soon"}).date(); !got.IsZero() {
		t.Fatalf("date of an unreadable internal date = %v, want the zero time", got)
	}
}

func TestARedirectionIsNotReadAsAnAnswerEvenWithJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMultipleChoices)
		if _, err := w.Write([]byte(`{"labels":[{"id":"INBOX","name":"INBOX"}]}`)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "t"}
	_, err := client.labels(context.Background())
	var failure *apiError
	if !errors.As(err, &failure) || failure.code != http.StatusMultipleChoices {
		t.Fatalf("labels = %v, want an apiError with status 300", err)
	}
}
