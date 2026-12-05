package mail

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
		calls.Add(1)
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
		{"wait never exceeds the cap", 10, 0, maxBackoff},
	}
	for _, tc := range cases {
		if got := client.delay(tc.attempt, tc.retryAfter); got != tc.want {
			t.Errorf("%s: delay = %v, want %v", tc.name, got, tc.want)
		}
	}
}
