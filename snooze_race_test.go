package mail

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func assertSnoozed(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig, id string) {
	t.Helper()
	if slices.Contains(fake.labelsOf(id), gmailInbox) {
		t.Errorf("labels of %s = %v, want no INBOX", id, fake.labelsOf(id))
	}
	if _, found := dateOf(t, config, id); !found {
		t.Errorf("the date of %s is gone", id)
	}
}

func TestASnoozeAskedWhileAReleaseIsInFlightWins(t *testing.T) {
	fake, _, _, config := writeMailbox(t)
	setDate(t, config, "0a1", time.Now().Add(-time.Minute))
	held, connector, instance := heldMailbox(t, fake, config, "/messages/batchModify")
	released := make(chan error, 1)
	go func() { released <- syncOnce(connector, config, fake) }()
	<-held.reached
	call := editCall(t, config, folderAll, map[string]string{paramIDs: "0a1", paramUntil: snoozeUntil(time.Hour)})
	snoozed := make(chan error, 1)
	go func() {
		_, err := instance.Run(context.Background(), operationSnooze, call)
		snoozed <- err
	}()
	close(held.resume)
	if err := errors.Join(<-released, <-snoozed); err != nil {
		t.Fatal(err)
	}
	assertSnoozed(t, fake, config, "0a1")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertSnoozed(t, fake, config, "0a1")
}

func TestAWriteThatGivesUpWaitingForAReleaseIsUnsent(t *testing.T) {
	fake, _, _, config := writeMailbox(t)
	setDate(t, config, "0a1", time.Now().Add(-time.Minute))
	held, connector, instance := heldMailbox(t, fake, config, "/messages/batchModify")
	released := make(chan error, 1)
	go func() { released <- syncOnce(connector, config, fake) }()
	<-held.reached
	before := modifyCount(fake)
	call := editCall(t, config, folderAll, map[string]string{paramIDs: "0a1", paramUntil: snoozeUntil(time.Hour)})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := instance.Run(ctx, operationSnooze, call)
	sent := modifyCount(fake) - before
	close(held.resume)
	if syncErr := <-released; syncErr != nil {
		t.Error(syncErr)
	}
	if !errors.Is(err, contracts.ErrConnectorUnsent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a snooze that gave up waiting = %v, want ErrConnectorUnsent and the deadline", err)
	}
	if sent != 0 {
		t.Errorf("%d writes reached Gmail while the release was in flight", sent)
	}
}

func TestAnInboxEventOlderThanTheSnoozeKeepsTheDate(t *testing.T) {
	fake, instance, connector, config := writeMailbox(t)
	fake.relabel("0a1", []string{gmailInbox})
	call := editCall(t, config, folderInbox, map[string]string{paramIDs: "0a1", paramUntil: snoozeUntil(time.Hour)})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertSnoozed(t, fake, config, "0a1")
}

func TestAMessagePutBackInTheInboxElsewhereLosesItsDate(t *testing.T) {
	fake, instance, connector, config := writeMailbox(t)
	call := editCall(t, config, folderInbox, map[string]string{paramIDs: "0a1", paramUntil: snoozeUntil(time.Hour)})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	fake.relabel("0a1", []string{gmailInbox})
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertReleased(t, fake, config, "0a1")
}

func TestASnoozeGmailNeverAppliedIsUndoneByTheNextPass(t *testing.T) {
	fake, instance, connector, config := writeMailbox(t)
	fake.modifyFailing = maxAttempts
	call := editCall(t, config, folderInbox, map[string]string{paramIDs: "0a1", paramUntil: snoozeUntil(time.Hour)})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err == nil {
		t.Fatal("an ambiguous snooze returned no error")
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertReleased(t, fake, config, "0a1")
	if got := listedIDs(t, instance, config, folderInbox); !slices.Contains(got, "0a1") {
		t.Errorf("inbox lists %v, want 0a1 back", got)
	}
}

func TestAReminderOfAMessageGmailNoLongerHasIsDropped(t *testing.T) {
	fake, _, connector, config := writeMailbox(t)
	setDate(t, config, "0d4", time.Now().Add(-time.Minute))
	fake.vanish("0d4")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if modifyCount(fake) != 1 {
		t.Fatal("the release never reached Gmail, the test proves nothing")
	}
	if _, found := dateOf(t, config, "0d4"); found {
		t.Error("the date of a message Gmail no longer has is kept")
	}
}
