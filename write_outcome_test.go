package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

var errVault = errors.New("vault unavailable")

type failingVault struct {
	noSecrets
}

func (failingVault) Secret(context.Context, string) (contracts.ConnectorSecret, error) {
	return contracts.ConnectorSecret{}, errVault
}

func TestAMissingOrFailingAccessTokenIsNeverPresentedAsAnUnsentWrite(t *testing.T) {
	missing := &account{}
	if _, err := missing.accessToken(context.Background()); !errors.Is(err, ErrSignInExpired) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("no secrets: %v, want ErrSignInExpired and no ErrConnectorUnsent", err)
	}
	failing := &account{secrets: failingVault{}}
	if _, err := failing.accessToken(context.Background()); !errors.Is(err, errVault) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("vault failure: %v, want the vault error and no ErrConnectorUnsent", err)
	}
}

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
			client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
			err := client.batchModify(context.Background(), modifyRequest{IDs: []string{"0a1"}})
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

func TestAnAnswerToAWriteNeverNamesTheBodyOfAnUnknownOutcome(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
	err := client.write(context.Background(), pathBatchModify, modifyRequest{IDs: []string{"0a1"}}, false)
	if err == nil || hits.Load() != 1 {
		t.Fatalf("a non-idempotent write answered 500 gave %v after %d sends, want one send and an error", err, hits.Load())
	}
	if definitelyNotApplied(err) {
		t.Errorf("an ambiguous answer is reported as definitely not applied: %v", err)
	}
}

func TestTheGuardSettleLeavesOutAnIdentifierTheOperatorWroteAfterTheObservation(t *testing.T) {
	guard := newGuardTable().of("mailbox")
	observed := guard.begin()
	if err := guard.mutate([]string{"0a1"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	var applied []string
	err := guard.settle([]string{"0a1", "0d4"}, observed, func(kept []string) error {
		applied = slices.Clone(kept)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(applied, []string{"0d4"}) {
		t.Fatalf("settle applied %v, want only 0d4", applied)
	}
}

func TestAPassStartForgetsTheWritesOfEarlierPasses(t *testing.T) {
	guard := newGuardTable().of("mailbox")
	if err := guard.mutate([]string{"0a1"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	guard.begin()
	if len(guard.lastWrite) != 0 {
		t.Errorf("a new pass still remembers %d earlier writes", len(guard.lastWrite))
	}
}
