package mail

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type uncertainSend struct {
	instance  *contracts.ConnectorInstance
	connector *contracts.Connector
	config    contracts.ConnectorConfig
	fake      *fakeGmail
	faults    *faults
	id        string
	resolve   func(string) error
}

func uncertainDraft(t *testing.T) uncertainSend {
	t.Helper()
	instance, connector, config, fake, fault := faultyFixture(t)
	draft := queuedDraft(t, instance, config)
	fake.setSendMode(sendModeCut)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if record := recordOf(t, config, draft.ID); record.State != mailbox.OutgoingUncertain {
		t.Fatalf("state = %s, want uncertain", record.State)
	}
	return uncertainSend{instance: instance, connector: connector, config: config, fake: fake, faults: fault, id: draft.ID, resolve: func(choice string) error {
		_, err := runDraftOp(t, instance, config, operationResolve, map[string]string{paramID: draft.ID, paramAs: choice})
		return err
	}}
}

func TestResolvingAnUncertainSendAsSentRemovesItAndNeverResends(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	fake.setSendMode(sendModeCut)
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationResolve, map[string]string{paramID: draft.ID, paramAs: resolvedSent}); err != nil {
		t.Fatalf("resolve as sent = %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); !errors.Is(err, ErrNoDraft) {
		t.Fatalf("draft read after sent = %v, want ErrNoDraft", err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want the single uncertain attempt", got)
	}
}

func TestResolvingAnUncertainSendAsDraftReturnsItToTheDrafts(t *testing.T) {
	uncertain := uncertainDraft(t)
	instance, config, draftID := uncertain.instance, uncertain.config, uncertain.id
	if err := uncertain.resolve(resolvedDraft); err != nil {
		t.Fatalf("resolve as draft = %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draftID}); err != nil {
		t.Fatalf("draft read after resolve as draft = %v", err)
	}
}

func TestResolvingAKnownOutcomeIsRefused(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	_, err := runDraftOp(t, instance, config, operationResolve, map[string]string{paramID: draft.ID, paramAs: resolvedSent})
	if !errors.Is(err, ErrNotUncertain) {
		t.Fatalf("resolve of a queued message = %v, want ErrNotUncertain", err)
	}
	if record := recordOf(t, config, draft.ID); record.State != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued", record.State)
	}
}

func TestResolvingWithAnotherChoiceIsRefused(t *testing.T) {
	uncertain := uncertainDraft(t)
	if err := uncertain.resolve("yes"); !errors.Is(err, ErrBadChoice) {
		t.Fatalf("resolve as yes = %v, want ErrBadChoice", err)
	}
}

func TestAnUnreadableRecordCanOnlyBeResolvedAsSent(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := queuedDraft(t, instance, config)
	if err := os.WriteFile(filepath.Join(instanceRoot(config), filepath.Join("outbox", draft.ID+".json")), []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := func(choice string) error {
		_, err := runDraftOp(t, instance, config, operationResolve, map[string]string{paramID: draft.ID, paramAs: choice})
		return err
	}
	if err := resolve(resolvedDraft); !errors.Is(err, ErrNotUncertain) {
		t.Fatalf("resolve unreadable as draft = %v, want ErrNotUncertain", err)
	}
	if err := resolve(resolvedSent); err != nil {
		t.Fatalf("resolve unreadable as sent = %v", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty", states)
	}
}
