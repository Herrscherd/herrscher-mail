package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func writeMailbox(t *testing.T) (*fakeGmail, *contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	return writeMailboxAt(t, time.Now)
}

func writeMailboxAt(t *testing.T, clock func() time.Time) (*fakeGmail, *contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("0a1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", "UNREAD"}, syncWhen()))
	fake.add(gmailMessage("0d4", "Friend <friend@mail.example>", "Plan", "On se voit", []string{"Label_1"}, syncWhen().Add(-time.Hour)))
	connector, config := mailboxConfigWith(t, fake, "bank.example", disk.OSFiles(), clock)
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	return fake, instance, connector, config
}

func editCall(t *testing.T, config contracts.ConnectorConfig, folder string, values map[string]string) contracts.OperationCall {
	t.Helper()
	path, err := contracts.ParseScopedPath(folder)
	if err != nil {
		t.Fatal(err)
	}
	return contracts.OperationCall{Target: config.Instance, Values: values, Paths: map[string]contracts.ScopedPath{paramFolder: path}}
}

func modifyCount(f *fakeGmail) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, path := range f.paths {
		if strings.HasSuffix(path, "/messages/batchModify") {
			count++
		}
	}
	return count
}

func listedIDs(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, folder string) []string {
	t.Helper()
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{
		Target: config.Instance, Values: map[string]string{paramFolder: folder},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	items := decoded[[]summary](t, output.Data)
	for index := range items {
		ids = append(ids, items[index].ID)
	}
	return ids
}

func TestMarkingReadRemovesUnreadRemotelyAndLocally(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	if _, err := instance.Run(context.Background(), operationMark, call); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fake.labelsOf("0a1"), mailbox.UnreadLabel) {
		t.Errorf("remote labels of 0a1 still hold UNREAD: %v", fake.labelsOf("0a1"))
	}
	output, err := instance.Run(context.Background(), operationRead, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramID: "0a1"}})
	if err != nil {
		t.Fatal(err)
	}
	if decoded[fullMessage](t, output.Data).Unread {
		t.Error("local copy of 0a1 is still unread after mark read")
	}
}

func TestMovingToTheArchiveLeavesTheInbox(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: mailbox.FolderArchive})
	if _, err := instance.Run(context.Background(), operationMove, call); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) {
		t.Errorf("remote labels of 0a1 still hold INBOX: %v", fake.labelsOf("0a1"))
	}
	if got := listedIDs(t, instance, config, mailbox.FolderArchive); len(got) != 2 {
		t.Errorf("archive lists %v, want 0a1 and the label message 0d4", got)
	}
}

func TestSnoozeRemovesFromInboxAndListsAsSnoozed(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) {
		t.Errorf("remote labels of 0a1 still hold INBOX after snooze")
	}
	if got := listedIDs(t, instance, config, mailbox.FolderSnoozed); len(got) != 1 || got[0] != "0a1" {
		t.Errorf("snoozed lists %v, want 0a1", got)
	}
}

func TestAWriteToAFolderTheMessageIsNotInIsRefusedBeforeAnyRemoteWrite(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	call := editCall(t, config, mailbox.FolderArchive, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	_, err := instance.Run(context.Background(), operationMark, call)
	if !errors.Is(err, ErrNotInFolder) {
		t.Fatalf("mark from archive = %v, want ErrNotInFolder", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent for a refused call", got)
	}
}

func TestAnUnknownOrExcludedIDRefusesTheWholeCallBeforeAnyRemoteWrite(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1,zz9", paramTo: choiceRead})
	if _, err := instance.Run(context.Background(), operationMark, call); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("mark with an unknown id = %v, want ErrNoMessage", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent for a refused call", got)
	}
	if !slices.Contains(fake.labelsOf("0a1"), mailbox.UnreadLabel) {
		t.Error("0a1 lost UNREAD although the call was refused")
	}
}

func TestOneCallChangesAtMostOneHundredMessages(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	ids := make([]string, 0, maxBatchIDs+1)
	for index := range maxBatchIDs + 1 {
		ids = append(ids, fmt.Sprintf("%x", 0x1000+index))
	}
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: strings.Join(ids, ","), paramTo: choiceRead})
	if _, err := instance.Run(context.Background(), operationMark, call); !errors.Is(err, ErrTooManyIDs) {
		t.Fatalf("mark of 101 ids = %v, want ErrTooManyIDs", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent for a refused call", got)
	}
}

func TestARemoteRefusalChangesNothingLocally(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	fake.modifyRefused = true
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	if _, err := instance.Run(context.Background(), operationMark, call); err == nil {
		t.Fatal("mark refused by Gmail returned no error")
	}
	output, err := instance.Run(context.Background(), operationRead, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramID: "0a1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !decoded[fullMessage](t, output.Data).Unread {
		t.Error("local copy of 0a1 changed although Gmail refused the write")
	}
}

func TestAnAmbiguousAnswerToAnIdempotentWriteIsRetried(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	fake.modifyFailing = 1
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	if _, err := instance.Run(context.Background(), operationMark, call); err != nil {
		t.Fatal(err)
	}
	if got := modifyCount(fake); got != 2 {
		t.Errorf("the write was sent %d times, want 2: one ambiguous answer, one replay", got)
	}
}

func TestANonIdempotentWriteIsNeverReplayedAfterAnAmbiguousAnswer(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := gmailClient{base: server.URL, http: server.Client(), token: "t", backoff: 0}
	if err := client.write(context.Background(), "/x", map[string]string{"a": "b"}, false); err == nil {
		t.Fatal("a 500 answer returned no error")
	}
	if hits != 1 {
		t.Errorf("a non idempotent write was sent %d times, want 1", hits)
	}
}

func TestASnoozeReleasesWhenDueAndTheSyncPutsTheMessageBack(t *testing.T) {
	now := syncWhen()
	fake, instance, connector, config := writeMailboxAt(t, followClock(&now))
	until := now.Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) || !slices.Contains(fake.labelsOf("0a1"), mailbox.UnreadLabel) {
		t.Errorf("remote labels of 0a1 = %v, want INBOX and UNREAD back", fake.labelsOf("0a1"))
	}
	if got := listedIDs(t, instance, config, mailbox.FolderSnoozed); len(got) != 0 {
		t.Errorf("snoozed still lists %v after release", got)
	}
}

func TestTheReleaseWaitsForTheAccountClock(t *testing.T) {
	now := time.Date(2099, 1, 3, 9, 0, 0, 0, time.UTC)
	fake, instance, connector, config := writeMailboxAt(t, followClock(&now))
	until := now.Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) {
		t.Errorf("remote labels of 0a1 = %v before the snooze is due, want no INBOX", fake.labelsOf("0a1"))
	}
	if got := listedIDs(t, instance, config, mailbox.FolderSnoozed); len(got) != 1 {
		t.Errorf("snoozed lists %v before the snooze is due, want 0a1 still waiting", got)
	}
	now = now.Add(2 * time.Hour)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.labelsOf("0a1"), mailbox.InboxLabel) {
		t.Errorf("remote labels of 0a1 = %v once due, want INBOX back", fake.labelsOf("0a1"))
	}
}

func TestAFailedReleaseKeepsTheDateForTheNextPass(t *testing.T) {
	now := syncWhen()
	fake, instance, connector, config := writeMailboxAt(t, followClock(&now))
	until := now.Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	fake.modifyRefused = true
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err == nil {
		t.Fatal("a refused release returned no error")
	}
	if got := listedIDs(t, instance, config, mailbox.FolderSnoozed); len(got) != 1 {
		t.Errorf("snoozed lists %v after a failed release, want 0a1 still waiting", got)
	}
}

func TestACorruptSnoozesFileIsAVisibleErrorAndIsNeverReplaced(t *testing.T) {
	_, instance, _, config := writeMailbox(t)
	path := filepath.Join(config.Dir, config.Instance.String(), "snoozes.json")
	garbage := []byte("{not json")
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if !errors.Is(err, ErrSnoozesUnreadable) {
		t.Fatalf("ls with a corrupt snoozes file = %v, want ErrSnoozesUnreadable", err)
	}
	if strings.Contains(err.Error(), "{not") {
		t.Errorf("the error names the content of the file: %q", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, garbage) {
		t.Errorf("the corrupt snoozes file was replaced by %q", got)
	}
}

func TestALocalWriteDuringARemoteAnswerIsNotOverwrittenByIt(t *testing.T) {
	root := t.TempDir()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Put(newMessage(gmailMessage("a1", "x@shop.example", "s", "b", []string{"INBOX", "UNREAD"}, syncWhen()))); err != nil {
		t.Fatal(err)
	}
	guard := newGuardTable(0).of(root)
	pass := &gmailSync{library: lib, guard: guard}
	observed := guard.now()
	if err := guard.mutate([]string{"a1"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	applied := false
	if err := pass.applyRemote("a1", observed, func() error { applied = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if applied {
		t.Error("a remote answer read before a local write was applied over it")
	}
	if !slices.Contains(pass.state.Retry, "a1") {
		t.Errorf("retry list = %v, want a1 to be verified again", pass.state.Retry)
	}
}

func TestAnExcludedRecipientBeyondTheCutStaysExcludedAfterStateChanges(t *testing.T) {
	fake, instance, _, config := writeMailbox(t)
	raw := rawMessage{ID: "b1", LabelIDs: []string{"INBOX"}, Payload: messagePart{Headers: []header{
		{Name: "From", Value: "shop@shop.example"},
		{Name: "To", Value: recipientsEndingWith(100, "x@bank.example")},
	}}}
	message := newMessage(raw)
	if strings.Contains(message.To, "bank.example") {
		t.Fatal("the stored recipients are not cut, the test proves nothing")
	}
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.Put(message); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	calls := map[string]contracts.OperationCall{
		operationMark:   editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "b1", paramTo: choiceStarred}),
		operationSnooze: editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "b1", paramUntil: until}),
	}
	for name, call := range calls {
		if _, err := instance.Run(context.Background(), name, call); !errors.Is(err, ErrNoMessage) {
			t.Errorf("%s of a message excluded beyond the cut = %v, want ErrNoMessage", name, err)
		}
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent for a message the mailbox excludes", got)
	}
	edited := mailbox.WithLabels(message, []string{"INBOX", mailbox.StarredLabel})
	if !mustExclude(t, "bank.example").ExcludesMessage(edited) {
		t.Error("a state change dropped the recipients beyond the cut from the exclusion")
	}
}

func TestAnUnreadableJSONFileNeverLeaksItsBytesInTheError(t *testing.T) {
	root := t.TempDir()
	secret := `{"leaked": "tresor-42"`
	if err := os.WriteFile(filepath.Join(root, "labels.json"), []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	var labels []mailbox.Label
	_, err = lib.ReadJSON("labels.json", &labels)
	if err == nil {
		t.Fatal("a corrupt file reads without error")
	}
	if strings.Contains(err.Error(), "tresor") || strings.Contains(err.Error(), "leaked") {
		t.Errorf("the error carries the bytes of the file: %q", err)
	}
}

func TestAnAmbiguousSnoozeGmailAppliedIsConfirmedAgainstTheAccountClock(t *testing.T) {
	now := syncWhen()
	fake, instance, connector, config := writeMailboxAt(t, followClock(&now))
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour).UTC().Format(time.RFC3339)
	fake.modifyFailing = maxAttempts
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramUntil: until})
	if _, err := instance.Run(context.Background(), operationSnooze, call); err == nil {
		t.Fatal("an ambiguous snooze returned no error")
	}
	if _, found := dateOf(t, config, "0a1"); !found {
		t.Fatal("the date of the ambiguous snooze was not kept, the test proves nothing")
	}
	if got := storedMessage(t, config, "0a1").LabelIDs; !slices.Contains(got, mailbox.InboxLabel) {
		t.Fatalf("stored labels of 0a1 = %v before the confirmation, want INBOX: the test proves nothing", got)
	}
	fake.mu.Lock()
	raw := fake.messages["0a1"]
	raw.LabelIDs = []string{"UNREAD"}
	fake.messages["0a1"] = raw
	fake.mu.Unlock()
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if got := storedMessage(t, config, "0a1").LabelIDs; slices.Contains(got, mailbox.InboxLabel) {
		t.Errorf("stored labels of 0a1 = %v after Gmail applied the snooze, want no INBOX", got)
	}
}
