package mail

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/gmail"
)

var errVault = errors.New("vault unavailable")

type failingVault struct {
	noSecrets
}

func (failingVault) Secret(context.Context, string) (contracts.ConnectorSecret, error) {
	return contracts.ConnectorSecret{}, errVault
}

func TestAMissingOrFailingAccessTokenIsNeverPresentedAsAnUnsentWrite(t *testing.T) {
	missing := &account{files: disk.OSFiles()}
	if _, err := missing.accessToken(context.Background()); !errors.Is(err, ErrSignInExpired) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("no secrets: %v, want ErrSignInExpired and no ErrConnectorUnsent", err)
	}
	failing := &account{secrets: failingVault{}, files: disk.OSFiles()}
	if _, err := failing.accessToken(context.Background()); !errors.Is(err, errVault) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("vault failure: %v, want the vault error and no ErrConnectorUnsent", err)
	}
}

func TestAWriteWithoutAnAccessTokenIsReportedAsUnsent(t *testing.T) {
	fake, _, connector, config := writeMailbox(t)
	instance, err := connector.Build(context.Background(), config, failingVault{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := instance.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	_, err = instance.Run(context.Background(), operationMark, call)
	if !errors.Is(err, errVault) || !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("a write without a token = %v, want the vault error and ErrConnectorUnsent", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent without a token", got)
	}
}

type scriptedWrites struct {
	statuses []int
	attempts *atomic.Int32
	answered func()
}

func (s scriptedWrites) RoundTrip(request *http.Request) (*http.Response, error) {
	attempt := int(s.attempts.Add(1))
	if attempt > len(s.statuses) {
		return nil, errInjected
	}
	s.answered()
	return &http.Response{StatusCode: s.statuses[attempt-1], Header: http.Header{"Location": {"/elsewhere"}}, Body: http.NoBody, Request: request}, nil
}

func TestAWriteKeepsItsOutcomeThroughTheAdapter(t *testing.T) {
	cases := []struct {
		name       string
		statuses   []int
		cancelled  bool
		budget     int
		notApplied bool
	}{
		{name: "never connected", budget: requestsPerPass, notApplied: true},
		{name: "cancelled after a rate limit", statuses: []int{http.StatusTooManyRequests}, cancelled: true, budget: requestsPerPass, notApplied: true},
		{name: "budget spent after a 503", statuses: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}, budget: 2},
		{name: "answered 502 before losing the server", statuses: []int{http.StatusBadGateway}, budget: requestsPerPass},
		{name: "redirected", statuses: []int{http.StatusFound}, budget: requestsPerPass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			answered, backoff := func() {}, time.Millisecond
			if tc.cancelled {
				answered, backoff = cancel, time.Hour
			}
			var attempts atomic.Int32
			writes := scriptedWrites{statuses: tc.statuses, attempts: &attempts, answered: answered}
			client := newRemote("http://gmail.invalid", &http.Client{Transport: writes}, "token", backoff).WithBudget(tc.budget)
			err := client.BatchModify(ctx, gmail.ModifyRequest{IDs: []string{"0a1"}})
			if err == nil {
				t.Fatal("the write succeeded")
			}
			if got := definitelyNotApplied(err); got != tc.notApplied {
				t.Errorf("definitelyNotApplied(%v) = %t, want %t", err, got, tc.notApplied)
			}
		})
	}
}
