package mail

import (
	"context"
	"errors"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type failingSecrets struct{}

func (failingSecrets) Secret(context.Context, string) (connector.Secret, error) {
	return connector.Secret{}, errors.New("sign-in expired")
}

func (failingSecrets) Replace(context.Context, string, connector.Secret) error {
	return nil
}

func TestATokenFailureLeavesLateAndExcludedMessagesOnTheirOwnPaths(t *testing.T) {
	instance, conn, config, fake := outboxFixture(t)
	late := queuedDraft(t, instance, config)
	backdate(t, config, late.ID, time.Now().Add(-(time.Hour + time.Minute)))
	if err := conn.Sync(context.Background(), config, failingSecrets{}); err == nil {
		t.Fatal("the token failure was not reported")
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: late.ID}); err != nil {
		t.Fatalf("late message did not return to the draft: %v", err)
	}
	if _, listed := outboxStates(t, instance, config)[late.ID]; listed {
		t.Fatal("late message stays in the outbox")
	}

	excluded := queuedDraft(t, instance, config)
	backdate(t, config, excluded.ID, time.Now().Add(-time.Second))
	excluding := config
	excluding.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "partner.test"}}
	if err := conn.Sync(context.Background(), excluding, failingSecrets{}); err == nil {
		t.Fatal("the token failure was not reported")
	}
	if got := recordOf(t, config, excluded.ID).State; got != mailbox.OutgoingBlocked {
		t.Fatalf("excluded message state = %s, want blocked", got)
	}

	due := queuedDraft(t, instance, config)
	backdate(t, config, due.ID, time.Now().Add(-time.Second))
	if err := conn.Sync(context.Background(), config, failingSecrets{}); err == nil {
		t.Fatal("a due message departed without a token")
	}
	if got := recordOf(t, config, due.ID).State; got != mailbox.OutgoingQueued {
		t.Fatalf("due message state = %s, want queued", got)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none without a token", got)
	}
}
