package mail

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func inOneHour() string {
	return time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
}

func TestASnoozeIsRefusedBeforeAnyRemoteWriteWhenTheDatesFileIsUnreadable(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	garbage := []byte("{not json")
	if err := os.WriteFile(filepath.Join(instanceRoot(config), "snoozes.json"), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	before := modifyCount(fake)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: inOneHour()})
	_, err := instance.Run(context.Background(), operationSnooze, call)
	if !errors.Is(err, ErrSnoozesUnreadable) || !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("snooze with an unreadable dates file = %v, want ErrSnoozesUnreadable and ErrConnectorUnsent", err)
	}
	if modifyCount(fake) != before {
		t.Error("a snooze was sent to Gmail although its date could not be stored")
	}
	if !slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) {
		t.Error("the remote message left the inbox although the snooze was refused")
	}
}

func TestARefusedSnoozeRestoresTheDateItReplaced(t *testing.T) {
	prior := time.Now().Add(48 * time.Hour).UTC()
	cases := []struct {
		name   string
		folder string
		prior  time.Time
	}{
		{name: "the message had a date", folder: mailbox.FolderSnoozed, prior: prior},
		{name: "the message had no date", folder: mailbox.FolderInbox},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, instance, _, config := writeMailbox(t)
			if !tc.prior.IsZero() {
				setDate(t, config, "0a1", tc.prior)
			}
			fake.modifyRefused = true
			before := modifyCount(fake)
			call := editCall(t, config, tc.folder, map[string]string{paramIDs: "0a1", paramUntil: inOneHour()})
			if _, err := instance.Run(context.Background(), operationSnooze, call); err == nil {
				t.Fatal("a refused snooze returned no error")
			}
			if modifyCount(fake) != before+1 {
				t.Fatal("the snooze never reached Gmail, the test proves nothing")
			}
			if got, _ := dateOf(t, config, "0a1"); !got.Equal(tc.prior) {
				t.Errorf("the date after a refused snooze is %v, want %v", got, tc.prior)
			}
		})
	}
}

func TestAnAmbiguousSnoozeKeepsItsDateAndAnswersTheError(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	fake.modifyFailing = maxAttempts
	until := inOneHour()
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err == nil {
		t.Fatal("an ambiguous snooze returned no error")
	}
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	dates, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	if _, found := dates["0a1"]; !found {
		t.Error("the date was removed although Gmail may have applied the snooze")
	}
}

func TestAReleaseWhoseDateTheOperatorTookOffSendsNothing(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: inOneHour()})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	root := instanceRoot(config)
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.SaveSnoozes(mailbox.Snoozes{"0a1": time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	due, err := lib.dueSnoozes(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "0a1" {
		t.Fatalf("due snoozes = %v, want 0a1", due)
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client := gmailClient{base: server.URL + "/users/me", http: server.Client(), token: fake.token, backoff: time.Millisecond}
	sync, err := newGmailSync(lib, mailbox.Exclusions{}, client, newGuardTable(0).of(root), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.forgetSnoozes("0a1"); err != nil {
		t.Fatal(err)
	}
	before := modifyCount(fake)
	if err := sync.releaseOne(context.Background(), "0a1"); err != nil {
		t.Fatal(err)
	}
	if modifyCount(fake) != before {
		t.Error("a message whose date the operator removed was released in Gmail")
	}
}

func TestRemovingAMessageIsNotBlockedByAnUnreadableDatesFile(t *testing.T) {
	_, _, _, config := writeMailbox(t)
	root := instanceRoot(config)
	garbage := []byte("{not json")
	path := filepath.Join(root, "snoozes.json")
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Remove("0d4"); err != nil {
		t.Fatalf("removing a message with an unreadable dates file = %v", err)
	}
	if lib.Has("0d4") {
		t.Error("the removed message is still stored")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, garbage) {
		t.Errorf("the unreadable dates file was replaced by %q", got)
	}
}

func TestAnEditSkipsAMessageThatVanishedAndAppliesTheOthers(t *testing.T) {
	_, _, _, config := writeMailbox(t)
	root := instanceRoot(config)
	a := &account{root: root, files: disk.OSFiles()}
	if err := a.applyEdit([]string{"gone", "0d4"}, mailbox.Change{Add: []string{mailbox.UnreadLabel}}); err != nil {
		t.Fatalf("an edit with a vanished message = %v", err)
	}
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	message, err := lib.Get("0d4")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.LabelIDs, mailbox.UnreadLabel) {
		t.Errorf("the present message has labels %v, want UNREAD applied", message.LabelIDs)
	}
}

func TestATidyKeepsAMessageTheOperatorStarredDuringThePass(t *testing.T) {
	_, _, _, config := writeMailbox(t)
	root := instanceRoot(config)
	a := &account{root: root, capacity: 1, guards: newGuardTable(0), files: disk.OSFiles(), provider: gmailProvider{}}
	guard := a.guards.of(root)
	stale, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	started := guard.now()
	err = guard.mutate([]string{"0d4"}, func() error {
		fresh, openErr := openLibrary(root)
		if openErr != nil {
			return openErr
		}
		message, getErr := fresh.Get("0d4")
		if getErr != nil {
			return getErr
		}
		return fresh.Put(mailbox.WithLabels(message, mailbox.Change{Add: []string{mailbox.StarredLabel}}.Apply(message.LabelIDs)))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.tidy(guard, stale, started); err != nil {
		t.Fatal(err)
	}
	fresh, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.Has("0d4") {
		t.Error("the message starred during the pass was evicted by a stale view")
	}
	if fresh.Has("0a1") {
		t.Error("the unstarred message stayed above the cap")
	}
}

func TestEvictionKeepsAMessageWithAWaitingDate(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index, id := range []string{"1", "2", "3", "4"} {
		if err := lib.Put(mailbox.Message{ID: id, Date: base.Add(time.Duration(index) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lib.evict(2, mailbox.Protected{"1": {}}); err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, message := range lib.List() {
		kept = append(kept, message.ID)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, []string{"1", "4"}) {
		t.Fatalf("kept %v, want the waiting 1 and the newest 4", kept)
	}
}

func TestAMoveIsRefusedBeforeAnyRemoteWriteWhenTheDatesFileIsUnreadable(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	if err := os.WriteFile(filepath.Join(instanceRoot(config), "snoozes.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := modifyCount(fake)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: mailbox.FolderArchive})
	_, err := instance.Run(context.Background(), operationMove, call)
	if !errors.Is(err, ErrSnoozesUnreadable) {
		t.Fatalf("move with an unreadable dates file = %v, want ErrSnoozesUnreadable", err)
	}
	if modifyCount(fake) != before {
		t.Error("a move was sent to Gmail although the dates it clears could not be read")
	}
}
