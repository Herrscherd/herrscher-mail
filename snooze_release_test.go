package mail

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func setDate(t *testing.T, config contracts.ConnectorConfig, id string, until time.Time) {
	t.Helper()
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.withSnoozes(func(dates mailbox.Snoozes) { dates[id] = until }); err != nil {
		t.Fatal(err)
	}
}

func dateOf(t *testing.T, config contracts.ConnectorConfig, id string) (time.Time, bool) {
	t.Helper()
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	dates, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	until, found := dates[id]
	return until, found
}

func TestADueReminderComesBackWhateverTheLocalCopySays(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		excluded string
		unstored bool
	}{
		{name: "the local copy still says inbox", id: "0a1", excluded: "bank.example"},
		{name: "the domain was excluded since", id: "0d4", excluded: "mail.example"},
		{name: "the message is no longer stored", id: "0d4", excluded: "bank.example", unstored: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, _, connector, config := writeMailbox(t)
			config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: tc.excluded}}
			if tc.unstored {
				discardStored(t, config, tc.id)
			}
			setDate(t, config, tc.id, time.Now().Add(-time.Minute))
			before := modifyCount(fake)
			if err := syncOnce(connector, config, fake); err != nil {
				t.Fatal(err)
			}
			if got := modifyCount(fake) - before; got != 1 {
				t.Errorf("%d releases sent, want 1", got)
			}
			assertReleased(t, fake, config, tc.id)
		})
	}
}

func discardStored(t *testing.T, config contracts.ConnectorConfig, id string) {
	t.Helper()
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Discard(id); err != nil {
		t.Fatal(err)
	}
}

func assertReleased(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig, id string) {
	t.Helper()
	if !slices.Contains(fake.labelsOf(id), mailbox.InboxLabel) {
		t.Errorf("labels of %s = %v, want INBOX", id, fake.labelsOf(id))
	}
	if _, found := dateOf(t, config, id); found {
		t.Error("the date is kept after the release")
	}
}

func TestAnExcludedMessageKeepsItsReminderUntilItsDate(t *testing.T) {
	fake, _, connector, config := writeMailbox(t)
	until := time.Now().Add(time.Hour).UTC()
	setDate(t, config, "0d4", until)
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "mail.example"}}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.expireCursors()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(storedIDs(t, config), "0d4") {
		t.Error("the excluded message is still stored")
	}
	if got, found := dateOf(t, config, "0d4"); !found || !got.Equal(until) {
		t.Errorf("the date of the excluded message = %v (present %t), want %v", got, found, until)
	}
}

func TestEveryReadReportsAnUnreadableDatesFile(t *testing.T) {
	_, instance, _, config := writeMailbox(t)
	if err := os.WriteFile(filepath.Join(instanceRoot(config), "snoozes.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	reads := map[string]map[string]string{
		operationLs:      {paramFolder: mailbox.FolderInbox},
		operationRead:    {paramID: "0a1"},
		operationFolders: {},
	}
	for operation, values := range reads {
		_, err := instance.Run(context.Background(), operation, contracts.OperationCall{Target: config.Instance, Values: values})
		if !errors.Is(err, ErrSnoozesUnreadable) {
			t.Errorf("%s with an unreadable dates file = %v, want ErrSnoozesUnreadable", operation, err)
		}
	}
}

func TestAReminderOfATrashedMessageIsDropped(t *testing.T) {
	fake, _, connector, config := writeMailbox(t)
	fake.relabel("0d4", []string{mailbox.TrashLabel})
	setDate(t, config, "0d4", time.Now().Add(-time.Minute))
	before := modifyCount(fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if modifyCount(fake) != before {
		t.Error("a message in the trash was put back in the inbox")
	}
	if _, found := dateOf(t, config, "0d4"); found {
		t.Error("the date of a message in the trash is kept")
	}
}

type heldAnswer struct {
	inner   http.Handler
	suffix  string
	reached chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (h *heldAnswer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, h.suffix) {
		h.inner.ServeHTTP(w, r)
		return
	}
	recorded := httptest.NewRecorder()
	h.inner.ServeHTTP(recorded, r)
	h.once.Do(func() {
		close(h.reached)
		<-h.resume
	})
	w.WriteHeader(recorded.Code)
	if _, err := w.Write(recorded.Body.Bytes()); err != nil {
		return
	}
}

func heldMailbox(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig, suffix string) (*heldAnswer, *contracts.Connector, *contracts.ConnectorInstance) {
	t.Helper()
	held := &heldAnswer{inner: fake, suffix: suffix, reached: make(chan struct{}), resume: make(chan struct{})}
	server := httptest.NewServer(held)
	t.Cleanup(server.Close)
	connector := newConnector(server.Client(), server.Client(), server.URL+"/users/me", time.Millisecond, 0)
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return held, connector, instance
}

func TestADateSetWhileASyncHoldsAStaleAnswerSurvives(t *testing.T) {
	fake, _, _, config := writeMailbox(t)
	fake.expireCursors()
	held, connector, instance := heldMailbox(t, fake, config, "/messages/0a1")
	done := make(chan error, 1)
	go func() { done <- syncOnce(connector, config, fake) }()
	<-held.reached
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: inOneHour()})
	_, snoozeErr := instance.Run(context.Background(), operationSnooze, call)
	close(held.resume)
	if err := <-done; err != nil {
		t.Error(err)
	}
	if snoozeErr != nil {
		t.Fatal(snoozeErr)
	}
	if _, found := dateOf(t, config, "0a1"); !found {
		t.Error("the sync erased the date the operator set while it ran")
	}
	if slices.Contains(storedMessage(t, config, "0a1").LabelIDs, mailbox.InboxLabel) {
		t.Error("the stale answer put the snoozed message back in the inbox")
	}
}

func TestAnAmbiguousSnoozeConfirmsADateDroppedMeanwhile(t *testing.T) {
	fake, _, _, config := writeMailbox(t)
	fake.modifyFailing = maxAttempts
	held, _, instance := heldMailbox(t, fake, config, "/messages/batchModify")
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: inOneHour()})
	done := make(chan error, 1)
	go func() {
		_, err := instance.Run(context.Background(), operationSnooze, call)
		done <- err
	}()
	<-held.reached
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	dropErr := lib.forgetSnoozes("0a1")
	close(held.resume)
	if err := <-done; err == nil {
		t.Error("an ambiguous snooze returned no error")
	}
	if dropErr != nil {
		t.Fatal(dropErr)
	}
	if _, found := dateOf(t, config, "0a1"); !found {
		t.Error("the date dropped during the write was not confirmed although Gmail may have applied the snooze")
	}
}

func TestADueSnoozeComesBackOnlyOnce(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "0a1", Subject: "Colis", Date: syncWhen()}); err != nil {
		t.Fatal(err)
	}
	if err = lib.SaveSnoozes(mailbox.Snoozes{"0a1": syncWhen().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	writer := &recordingLabelWriter{}
	snoozes := &snoozePass{library: lib, guard: newGuardTable(0).of(lib.Root()), clock: syncWhen, writer: writer}
	for range 2 {
		if err = snoozes.release(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if writer.calls != 1 {
		t.Errorf("two passes wrote the return of a due message %d times, want once", writer.calls)
	}
	message, err := lib.Get("0a1")
	if err != nil {
		t.Fatal(err)
	}
	if !message.HasID(mailbox.InboxLabel) || !message.HasID(mailbox.UnreadLabel) {
		t.Errorf("stored labels = %v, want INBOX and UNREAD", message.LabelIDs)
	}
}
