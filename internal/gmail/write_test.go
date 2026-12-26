package gmail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

var errInjected = errors.New("injected failure")

type writeCase struct {
	name     string
	status   int
	body     string
	attempts int32
	wantSign error
	wantForb bool
}

const writeMarker = "body-marker-never-shown"

func writeCases() []writeCase {
	return []writeCase{
		{name: "bad request", status: http.StatusBadRequest, body: writeMarker, attempts: 1},
		{name: "unauthorized", status: http.StatusUnauthorized, body: writeMarker, attempts: 1, wantSign: ErrSignInExpired},
		{name: "permission", status: http.StatusForbidden, body: `{"error":{"message":"` + writeMarker + `","errors":[{"reason":"insufficientPermissions"}]}}`, attempts: 1, wantForb: true},
		{name: "quota", status: http.StatusForbidden, body: `{"error":{"message":"` + writeMarker + `","errors":[{"reason":"userRateLimitExceeded"}]}}`, attempts: maxAttempts},
		{name: "not found", status: http.StatusNotFound, body: writeMarker, attempts: 1},
		{name: "throttled", status: http.StatusTooManyRequests, body: writeMarker, attempts: maxAttempts},
		{name: "server error", status: http.StatusInternalServerError, body: writeMarker, attempts: maxAttempts},
	}
}

func TestAnAnswerToAWriteIsClassifiedAndItsBodyNeverReachesTheError(t *testing.T) {
	for _, tc := range writeCases() {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(tc.status)
				if _, err := fmt.Fprint(w, tc.body); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			client := New(server.URL, server.Client(), "token", time.Millisecond)
			err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
			checkWriteCase(t, tc, err, hits.Load())
		})
	}
}

func checkWriteCase(t *testing.T, tc writeCase, err error, sent int32) {
	t.Helper()
	if err == nil {
		t.Fatal("the write returned no error")
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("status %d is reported as ErrConnectorUnsent: %v", tc.status, err)
	}
	if sent != tc.attempts {
		t.Errorf("status %d was sent %d times, want %d", tc.status, sent, tc.attempts)
	}
	if tc.wantSign != nil && !errors.Is(err, tc.wantSign) {
		t.Errorf("status %d = %v, want %v", tc.status, err, tc.wantSign)
	}
	if tc.wantForb && !errors.Is(err, contracts.ErrConnectorForbidden) {
		t.Errorf("permission refusal = %v, want ErrConnectorForbidden", err)
	}
	if strings.Contains(err.Error(), writeMarker) || strings.Contains(err.Error(), "insufficientPermissions") {
		t.Errorf("the error carries the response body: %q", err)
	}
}

func TestAnAnswerToANonIdempotentWriteIsAmbiguousAndSentOnce(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, server.Client(), "token", time.Millisecond)
	err := client.write(context.Background(), pathBatchModify, ModifyRequest{IDs: []string{"0a1"}}, false)
	var uncertain UncertainError
	if !errors.As(err, &uncertain) || hits.Load() != 1 {
		t.Fatalf("a non-idempotent write answered 500 gave %v after %d sends, want one send and UncertainError", err, hits.Load())
	}
}

func TestAWriteThatNeverConnectsIsUnsent(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	client := New(server.URL, &http.Client{}, "token", time.Millisecond)
	server.Close()
	err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
	var uncertain UncertainError
	if !errors.Is(err, ErrUnreachable) || !errors.Is(err, contracts.ErrConnectorUnsent) || errors.As(err, &uncertain) {
		t.Errorf("a write that never connected = %v, want ErrUnreachable and ErrConnectorUnsent, not uncertain", err)
	}
}

type unreachableOnce struct {
	attempts *atomic.Int32
}

func (u unreachableOnce) RoundTrip(request *http.Request) (*http.Response, error) {
	if u.attempts.Add(1) == 1 {
		return nil, errInjected
	}
	return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody, Request: request}, nil
}

func TestAWriteThatNeverConnectedIsTriedAgain(t *testing.T) {
	var attempts atomic.Int32
	client := New("http://gmail.invalid", &http.Client{Transport: unreachableOnce{attempts: &attempts}}, "token", time.Millisecond)
	if err := client.write(context.Background(), pathBatchModify, ModifyRequest{IDs: []string{"0a1"}}, false); err != nil {
		t.Errorf("a write that connects at its second attempt = %v, want success", err)
	}
	if attempts.Load() != 2 {
		t.Errorf("the write made %d attempts, want 2", attempts.Load())
	}
}

func TestAWriteCutThenRefusedAConnectionStaysUnknown(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := server.Listener.Close(); err != nil {
			t.Error(err)
		}
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, &http.Client{}, "token", time.Millisecond)
	err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
	var uncertain UncertainError
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("the write = %v, want its last attempt to find no server", err)
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) || !errors.As(err, &uncertain) {
		t.Errorf("a write answered 502 before losing the server is reported as unsent: %v", err)
	}
}

type limitedThenCancelled struct {
	cancel context.CancelFunc
}

func (l limitedThenCancelled) RoundTrip(request *http.Request) (*http.Response, error) {
	l.cancel()
	return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: http.NoBody, Request: request}, nil
}

func TestAWriteCancelledAfterARateLimitIsNotApplied(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := New("http://gmail.invalid", &http.Client{Transport: limitedThenCancelled{cancel: cancel}}, "token", time.Hour)
	err := client.BatchModify(ctx, ModifyRequest{IDs: []string{"0a1"}})
	var uncertain UncertainError
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled write = %v, want context.Canceled", err)
	}
	if errors.As(err, &uncertain) {
		t.Errorf("a write refused for its rate then cancelled is reported as possibly applied: %v", err)
	}
}

func TestAWriteSpendsItsBudgetOnEveryAttempt(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, server.Client(), "token", time.Millisecond).WithBudget(2)
	err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
	var status StatusError
	var uncertain UncertainError
	if hits.Load() != 2 {
		t.Errorf("a write with two requests left sent %d", hits.Load())
	}
	if !errors.Is(err, ErrBudgetSpent) || !errors.As(err, &status) || status.Code != http.StatusServiceUnavailable {
		t.Errorf("the write = %v, want the spent budget and the last answer", err)
	}
	if !errors.As(err, &uncertain) {
		t.Errorf("a budget spent after a 503 is not uncertain: %v", err)
	}
}

func TestAWriteNeverFollowsARedirect(t *testing.T) {
	var followed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, pathBatchModify) {
			followed.Add(1)
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, server.Client(), "token", time.Millisecond)
	err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
	var uncertain UncertainError
	if err == nil || followed.Load() != 0 {
		t.Fatalf("a redirected write gave %v after following %d redirects, want an error and none followed", err, followed.Load())
	}
	if !errors.As(err, &uncertain) {
		t.Errorf("a redirected write is not uncertain: %v", err)
	}
}
