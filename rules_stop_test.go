package mail

import (
	"context"
	"errors"
	"net/http"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type recordingLabelWriter struct {
	outcomes []error
	calls    int
}

func (w *recordingLabelWriter) relabel(_ context.Context, _ []string, _ mailbox.Change) error {
	w.calls++
	if w.calls <= len(w.outcomes) {
		return w.outcomes[w.calls-1]
	}
	return nil
}

func ruleCommitFixture(t *testing.T) (*library, *mailboxGuard, []mailbox.Verdict) {
	t.Helper()
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"n1", "n2"} {
		if err = lib.Put(mailbox.Message{ID: id, From: "shop@shop.example", Subject: "Colis", Date: ruleFuture()}); err != nil {
			t.Fatal(err)
		}
	}
	verdicts := []mailbox.Verdict{
		{Message: mailbox.Message{ID: "n1", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{"Label_1"}}},
		{Message: mailbox.Message{ID: "n2", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{mailbox.StarredLabel}}},
	}
	return lib, newGuardTable(0).of(t.TempDir()), verdicts
}

func TestRuleBatchesStopOnlyOnServiceAndBudgetErrors(t *testing.T) {
	stops := []struct {
		name    string
		err     error
		wantRun int
	}{
		{name: "budget spent", err: gmail.ErrBudgetSpent, wantRun: 1},
		{name: "sign in expired", err: ErrSignInExpired, wantRun: 1},
		{name: "connector forbidden", err: contracts.ErrConnectorForbidden, wantRun: 1},
		{name: "too many requests", err: &apiError{code: http.StatusTooManyRequests}, wantRun: 1},
		{name: "forbidden", err: &apiError{code: http.StatusForbidden}, wantRun: 1},
		{name: "server error", err: &apiError{code: http.StatusInternalServerError}, wantRun: 1},
		{name: "bad request", err: &apiError{code: http.StatusBadRequest}, wantRun: 2},
	}
	for _, stop := range stops {
		t.Run(stop.name, func(t *testing.T) {
			lib, guard, verdicts := ruleCommitFixture(t)
			writer := &recordingLabelWriter{outcomes: []error{stop.err}}
			sync := &rulesPass{library: lib, guard: guard, writer: writer}
			err := sync.commitRules(context.Background(), verdicts, guard.now())
			if !errors.Is(err, stop.err) {
				t.Errorf("commit error = %v, want %v", err, stop.err)
			}
			if writer.calls != stop.wantRun {
				t.Errorf("relabel calls = %d, want %d", writer.calls, stop.wantRun)
			}
		})
	}
}
