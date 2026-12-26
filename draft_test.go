package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

type gatedReader struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	data    io.Reader
}

func (g *gatedReader) Read(p []byte) (int, error) {
	g.once.Do(func() {
		close(g.started)
		<-g.release
	})
	return g.data.Read(p)
}

func mustPath(t *testing.T, value string) contracts.ScopedPath {
	t.Helper()
	path, err := contracts.ParseScopedPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func draftCall(t *testing.T, config contracts.ConnectorConfig, values map[string]string) contracts.OperationCall {
	t.Helper()
	if values == nil {
		values = make(map[string]string)
	}
	values[paramMailbox] = "INBOX"
	return contracts.OperationCall{
		Target: config.Instance,
		Values: values,
		Paths:  map[string]contracts.ScopedPath{paramFolder: mustPath(t, mailbox.FolderDrafts)},
	}
}

func writeDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) (mailbox.Draft, error) {
	t.Helper()
	output, err := instance.Run(context.Background(), operationDraft, draftCall(t, config, values))
	if err != nil {
		return mailbox.Draft{}, err
	}
	return decoded[mailbox.Draft](t, output.Data), nil
}

func runDraftOp(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, name string, values map[string]string) (contracts.OperationOutput, error) {
	t.Helper()
	return instance.Run(context.Background(), name, draftCall(t, config, values))
}

func attachTo(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id, name string, source io.Reader) (mailbox.Draft, error) {
	t.Helper()
	call := draftCall(t, config, map[string]string{paramID: id, paramAttachmentName: name})
	call.Sources = map[string]io.Reader{paramFile: source}
	call.MaxBytes = mailbox.MaxAttachmentBytes
	output, err := instance.Run(context.Background(), operationAttach, call)
	if err != nil {
		return mailbox.Draft{}, err
	}
	return decoded[mailbox.Draft](t, output.Data), nil
}

func draftListingOf(t *testing.T, output contracts.OperationOutput) draftListing {
	t.Helper()
	raw, err := json.Marshal(output.Meta)
	if err != nil {
		t.Fatal(err)
	}
	var listing draftListing
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	return listing
}

func longRecipients(count int) string {
	addresses := make([]string, 0, count)
	for index := range count {
		addresses = append(addresses, fmt.Sprintf("person%03d@partner.test", index))
	}
	return strings.Join(addresses, ", ")
}

func seededMailbox(t *testing.T, excluded ...string) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	fake.add(gmailMessage("m1", "Alice <alice@partner.test>", "Hello", "body", []string{"INBOX"}, syncWhen()))
	return mailboxWith(t, fake, excluded...)
}

func mailboxWith(t *testing.T, fake *fakeGmail, excluded ...string) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	return mailboxWithFiles(t, fake, disk.OSFiles(), excluded...)
}

func mailboxWithFiles(t *testing.T, fake *fakeGmail, files disk.Files, excluded ...string) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	setting := "bank.example"
	if len(excluded) > 0 {
		setting = excluded[0]
	}
	connector, config := mailboxConfigWith(t, fake, setting, files, time.Now)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance, connector, config, fake
}

func createDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) mailbox.Draft {
	t.Helper()
	created, err := writeDraft(t, instance, config, values)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestADraftIsWrittenReadAndListedWithoutBeingSent(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	written := createDraft(t, instance, config, map[string]string{
		paramFrom: "me@example.test", paramRecipients: "alice@partner.test", paramSubject: "Hello", paramBody: "text",
	})
	if written.ID == "" || written.Subject != "Hello" {
		t.Fatalf("written draft = %+v", written)
	}
	listed, err := runDraftOp(t, instance, config, operationDrafts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if items := decoded[[]draftSummary](t, listed.Data); len(items) != 1 || items[0].ID != written.ID {
		t.Errorf("drafts = %+v, want the single draft %s", items, written.ID)
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: written.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[mailbox.Draft](t, read.Data); got.Body != "text" {
		t.Errorf("draft-read body = %q, want text", got.Body)
	}
}

func TestAnUnsetSenderIsTheMailboxAddress(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	created := createDraft(t, instance, config, map[string]string{paramRecipients: "alice@partner.test"})
	if created.From != fakeAddress {
		t.Errorf("from = %q, want the mailbox address %s", created.From, fakeAddress)
	}
}

func TestAnExplicitIdNeedsAnExistingDraft(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: "absent", paramSubject: "x"}); !errors.Is(err, ErrNoDraft) {
		t.Errorf("write with an unknown id = %v, want ErrNoDraft", err)
	}
}

func TestAnUnreadableDraftIsKeptByReadsWritesAndSync(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	path := filepath.Join(instanceRoot(config), draftFile("d2"))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("{not json")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: "d2"}); !errors.Is(err, ErrUnreadableDraft) {
		t.Errorf("draft-read of a corrupt draft = %v, want ErrUnreadableDraft", err)
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: "d2", paramSubject: "new"}); !errors.Is(err, ErrUnreadableDraft) {
		t.Errorf("write over a corrupt draft = %v, want ErrUnreadableDraft", err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the corrupt draft was removed: %v", err)
	}
	if !bytes.Equal(kept, corrupt) {
		t.Errorf("the corrupt draft was rewritten: %q", kept)
	}
}

func TestTheDraftsListingNamesUnreadableDraftsInsteadOfFailing(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	createDraft(t, instance, config, map[string]string{paramSubject: "fine"})
	path := filepath.Join(instanceRoot(config), draftFile("d2"))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := runDraftOp(t, instance, config, operationDrafts, nil)
	if err != nil {
		t.Fatalf("drafts with a corrupt draft = %v, want the listing", err)
	}
	if items := decoded[[]draftSummary](t, listed.Data); len(items) != 1 {
		t.Errorf("drafts = %+v, want the readable draft only", items)
	}
	if got := draftListingOf(t, listed).Unreadable; len(got) != 1 || got[0] != "d2" {
		t.Errorf("unreadable drafts = %v, want [d2]", got)
	}
}

func TestDiscardRemovesAnUnreadableDraft(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	path := filepath.Join(instanceRoot(config), draftFile("d2"))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDiscard, map[string]string{paramID: "d2"}); err != nil {
		t.Fatalf("discard of a corrupt draft = %v, want success", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the discarded corrupt draft is still stored: %v", err)
	}
}

func TestTheDraftsListingIsCappedAndSaysSo(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	for index := range ListMessages + 1 {
		createDraft(t, instance, config, map[string]string{paramSubject: fmt.Sprintf("draft %d", index)})
	}
	listed, err := runDraftOp(t, instance, config, operationDrafts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if items := decoded[[]draftSummary](t, listed.Data); len(items) != ListMessages {
		t.Errorf("listed %d drafts, want %d", len(items), ListMessages)
	}
	if !draftListingOf(t, listed).Truncated {
		t.Error("a capped listing does not say it was cut")
	}
}

func TestAFullListingOfTheLargestDraftsFitsItsDataCap(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	store := draftStore(instanceRoot(config))
	costly := strings.Repeat("<", mailbox.MaxFieldBytes)
	const address = " <alice@partner.test>"
	recipient := `"` + costly[:mailbox.MaxFieldBytes-len(address)-2] + `"` + address
	for index := range ListMessages {
		draft := mailbox.Draft{ID: fmt.Sprintf("d%03d", index), To: recipient, Cc: recipient, Bcc: recipient, Subject: costly}
		if err := validateDraft(draft); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveDraft(draft); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := runDraftOp(t, instance, config, operationDrafts, nil)
	if err != nil {
		t.Fatalf("listing of the largest drafts = %v, want it to fit", err)
	}
	if items := decoded[[]draftSummary](t, listed.Data); len(items) != ListMessages {
		t.Errorf("listed %d drafts, want %d", len(items), ListMessages)
	}
}

func TestSyncAndEvictionLeaveDraftsAndTheirAttachmentsAlone(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	created := createDraft(t, instance, config, map[string]string{paramSubject: "keep"})
	attached, err := attachTo(t, instance, config, created.ID, "notes.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if err = syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	root := instanceRoot(config)
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if evictErr := lib.evict(0, nil); evictErr != nil {
		t.Fatal(evictErr)
	}
	for _, path := range []string{draftFile(created.ID), filepath.Join(draftFilesDir(created.ID), attached.Attachments[0].File)} {
		if _, statErr := os.Stat(filepath.Join(root, path)); statErr != nil {
			t.Errorf("%s was touched by sync or eviction: %v", path, statErr)
		}
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[mailbox.Draft](t, read.Data); got.Subject != "keep" || len(got.Attachments) != 1 {
		t.Errorf("draft after sync = %+v", got)
	}
}

func TestAnExcludedDraftIsHiddenExceptFromDiscard(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	created := createDraft(t, instance, config, map[string]string{paramRecipients: "alice@partner.test"})
	narrowed := config
	narrowed.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "partner.test"}}
	hidden, err := connector.Build(context.Background(), narrowed, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := hidden.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if _, readErr := runDraftOp(t, hidden, narrowed, operationDraftRead, map[string]string{paramID: created.ID}); !errors.Is(readErr, ErrNoDraft) {
		t.Errorf("draft-read of an excluded draft = %v, want ErrNoDraft", readErr)
	}
	listed, err := runDraftOp(t, hidden, narrowed, operationDrafts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if items := decoded[[]draftSummary](t, listed.Data); len(items) != 0 {
		t.Errorf("drafts lists an excluded draft: %+v", items)
	}
	if _, err := runDraftOp(t, hidden, narrowed, operationCheck, map[string]string{paramID: created.ID}); !errors.Is(err, ErrNoDraft) {
		t.Errorf("check of an excluded draft = %v, want ErrNoDraft", err)
	}
	if _, err := attachTo(t, hidden, narrowed, created.ID, "a.txt", strings.NewReader("x")); !errors.Is(err, ErrNoDraft) {
		t.Errorf("attach to an excluded draft = %v, want ErrNoDraft", err)
	}
	if _, err := runDraftOp(t, hidden, narrowed, operationDiscard, map[string]string{paramID: created.ID}); err != nil {
		t.Errorf("discard of an excluded draft = %v, want success", err)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFile(created.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the discarded draft is still stored: %v", err)
	}
}

func TestAWriteToAnExcludedDomainIsRefusedAndStoresNothing(t *testing.T) {
	instance, _, config, _ := seededMailbox(t, "partner.test")
	if _, err := writeDraft(t, instance, config, map[string]string{paramRecipients: "alice@partner.test"}); !errors.Is(err, ErrExcludedAddress) {
		t.Fatalf("a draft to an excluded domain = %v, want ErrExcludedAddress", err)
	}
	ids, err := draftStore(instanceRoot(config)).DraftIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Errorf("the refused draft is stored: %v", ids)
	}
}

func TestAnExcludedRecipientHidesADraftWhicheverFieldHoldsIt(t *testing.T) {
	const visible, excluded = "me@example.test", "alice@partner.test"
	drafts := map[string]mailbox.Draft{
		"From": {From: excluded, To: visible},
		"To":   {From: visible, To: excluded},
		"Cc":   {From: visible, To: visible, Cc: excluded},
		"Bcc":  {From: visible, To: visible, Bcc: excluded},
	}
	for field, draft := range drafts {
		t.Run(field, func(t *testing.T) {
			if !draft.ExcludedBy(mustExclude(t, "partner.test")) {
				t.Errorf("a draft with an excluded domain in %s only is not excluded", field)
			}
			if draft.ExcludedBy(mustExclude(t, "other.test")) {
				t.Error("a draft is excluded by an unrelated domain")
			}
		})
	}
}

func TestDraftsOfTheSameDateAreListedByIdentifier(t *testing.T) {
	_, _, config, _ := seededMailbox(t)
	store := draftStore(instanceRoot(config))
	when := syncWhen()
	for identifier, updated := range map[string]time.Time{"c": when, "a": when, "b": when, "z": when.Add(time.Hour)} {
		if err := store.SaveDraft(mailbox.Draft{ID: identifier, Updated: updated}); err != nil {
			t.Fatal(err)
		}
	}
	box := &account{root: instanceRoot(config), guards: newGuardTable(0), files: disk.OSFiles()}
	listed, _, err := box.drafting().visibleDrafts()
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for index := range listed {
		order = append(order, listed[index].ID)
	}
	if got := strings.Join(order, " "); got != "z a b c" {
		t.Errorf("drafts = %q, want the newest first then the identifiers in order", got)
	}
}

func TestAReplyToAnExcludedMessageIsRefusedLikeAnAbsentOne(t *testing.T) {
	instance, _, config, _ := seededMailbox(t, "partner.test")
	for _, reply := range []string{"m1", "missing"} {
		if _, err := writeDraft(t, instance, config, map[string]string{paramReply: reply}); !errors.Is(err, ErrNoMessage) {
			t.Errorf("reply to %q = %v, want ErrNoMessage", reply, err)
		}
	}
}

func TestAReplyFillsTheRecipientsSubjectAndThread(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m1", paramAll: allRecipientsValue})
	if reply.To != "Alice <alice@partner.test>" {
		t.Errorf("to = %q", reply.To)
	}
	if reply.Cc != "" {
		t.Errorf("cc = %q, want the mailbox address removed from the copy", reply.Cc)
	}
	if reply.Subject != "Re: Hello" || reply.ReplyTo != "m1" {
		t.Errorf("subject = %q, reply to = %q", reply.Subject, reply.ReplyTo)
	}
	edited, err := writeDraft(t, instance, config, map[string]string{paramID: reply.ID, paramRecipients: "bob@partner.test"})
	if err != nil {
		t.Fatal(err)
	}
	if edited.To != "bob@partner.test" || edited.ReplyTo != "m1" {
		t.Errorf("edited reply = To %q, reply to %q", edited.To, edited.ReplyTo)
	}
}

func TestAReplyKeepsOnlyValidReferenceIdentifiers(t *testing.T) {
	fake := newFakeGmail()
	message := gmailMessage("m2", "Alice <alice@partner.test>", "Hello", "body", []string{"INBOX"}, syncWhen())
	message.Payload.Headers = append(
		message.Payload.Headers,
		header{Name: mimetext.HeaderMessageID, Value: "bad id"},
		header{Name: mimetext.HeaderReferences, Value: "<a@x><b@x> broken <d\x07@x> <c@x"},
	)
	fake.add(message)
	instance, _, config, _ := mailboxWith(t, fake)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m2"})
	if reply.InReplyTo != "" {
		t.Errorf("in reply to = %q, want none for a message id that is not an identifier", reply.InReplyTo)
	}
	if reply.References != "<a@x> <b@x>" {
		t.Errorf("references = %q, want only the valid identifiers", reply.References)
	}
}

func TestAllCopiesOnlyWithTheTrueValueAndAReply(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	cases := []struct {
		name   string
		values map[string]string
		want   error
	}{
		{"all without a reply", map[string]string{paramAll: allRecipientsValue}, ErrAllNeedsReply},
		{"all with another value", map[string]string{paramAll: "yes", paramReply: "m1"}, ErrBadChoice},
		{"all with the answer value", map[string]string{paramAll: "everyone", paramReply: "m1"}, ErrBadChoice},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := writeDraft(t, instance, config, tc.values); !errors.Is(err, tc.want) {
				t.Errorf("write = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestACutRecipientListIsNeverCopiedPartially(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	long := gmailMessage("m2", "Alice <alice@partner.test>", "Long", "body", []string{"INBOX"}, syncWhen())
	long.Payload.Headers[1].Value = longRecipients(200)
	fake.add(long)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	refused := []map[string]string{
		{paramReply: "m2"},
		{paramReply: "m2", paramAll: allRecipientsValue},
		{paramReply: "m2", paramAll: allRecipientsValue, paramRecipients: "bob@partner.test"},
	}
	for _, values := range refused {
		if _, err := writeDraft(t, instance, config, values); !errors.Is(err, ErrCopyRecipients) {
			t.Errorf("reply with %v = %v, want ErrCopyRecipients", values, err)
		}
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramReply: "m2", paramRecipients: "bob@partner.test"}); err != nil {
		t.Errorf("reply with its own recipients = %v, want success", err)
	}
}

func TestAFieldTooLargeNamesItsField(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	_, err := writeDraft(t, instance, config, map[string]string{paramRecipients: strings.Repeat("a", mailbox.MaxFieldBytes+1)})
	var field fieldError
	if !errors.As(err, &field) {
		t.Fatalf("write = %v, want a field error", err)
	}
	if got := field.MessageParams()["Field"]; got != "To" {
		t.Errorf("field param = %v, want To", got)
	}
}

func TestAReferenceThatIsNotAnIdentifierIsRefused(t *testing.T) {
	base := mailbox.Draft{From: "me@example.test", To: "bob@example.test", Subject: "s"}
	cases := map[string]mailbox.Draft{
		"header injected through the reference": withReferences(base, "<a@b>\r\nBcc: x@evil.test", ""),
		"reference without brackets":            withReferences(base, "a@b", ""),
		"blank inside a references item":        withReferences(base, "", "<a b>"),
		"control character in the reply":        withReferences(base, "<a\x00b@x>", ""),
		"control character in the references":   withReferences(base, "", "<a@b> <c\x7f@d>"),
	}
	for name, draft := range cases {
		if err := validateDraft(draft); !errors.Is(err, ErrBadReference) {
			t.Errorf("%s: validate = %v, want ErrBadReference", name, err)
		}
	}
	valid := withReferences(base, "<a@b>", "<a@b> <c@d>")
	if err := validateDraft(valid); err != nil {
		t.Errorf("valid references = %v, want none", err)
	}
}

func withReferences(base mailbox.Draft, inReplyTo, references string) mailbox.Draft {
	base.InReplyTo = inReplyTo
	base.References = references
	return base
}

func TestAControlCharacterIsRefusedInTheHeaders(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	for _, values := range []map[string]string{
		{paramSubject: "a\x07b"},
		{paramRecipients: "alice@partner.test\x00"},
	} {
		if _, err := writeDraft(t, instance, config, values); !errors.Is(err, ErrHeaderBreak) {
			t.Errorf("write %q = %v, want ErrHeaderBreak", values, err)
		}
	}
}

func TestHeaderBreaksAndBadAddressesAreRefusedAsUnsent(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	cases := []struct {
		name   string
		values map[string]string
		want   error
	}{
		{"line break in recipients", map[string]string{paramRecipients: "alice@partner.test\r\nBcc: x@evil.test"}, ErrHeaderBreak},
		{"line break in subject", map[string]string{paramSubject: "a\nBcc: x@evil.test"}, ErrHeaderBreak},
		{"invalid address", map[string]string{paramRecipients: "not an address"}, ErrBadAddress},
		{"subject too large", map[string]string{paramSubject: strings.Repeat("s", mailbox.MaxFieldBytes+1)}, ErrFieldTooLarge},
		{"body too large", map[string]string{paramBody: strings.Repeat("b", mailbox.MaxDraftBody+1)}, ErrBodyTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := writeDraft(t, instance, config, tc.values)
			if !errors.Is(err, tc.want) {
				t.Fatalf("write = %v, want %v", err, tc.want)
			}
			if !errors.Is(err, contracts.ErrConnectorUnsent) {
				t.Errorf("write = %v, want it marked ErrConnectorUnsent", err)
			}
		})
	}
}

func TestAttachmentsAreSanitizedCountedAndCapped(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	for _, name := range []string{"../escape", ".env", "a\nb", "sub/dir.txt", ""} {
		if _, err := attachTo(t, instance, config, id, name, strings.NewReader("x")); !errors.Is(err, ErrBadAttachmentName) {
			t.Errorf("attach named %q = %v, want ErrBadAttachmentName", name, err)
		}
	}
	oversized := io.LimitReader(zeroes{}, mailbox.MaxAttachmentBytes+1)
	if _, err := attachTo(t, instance, config, id, "big.bin", oversized); !errors.Is(err, contracts.ErrConnectorTooLarge) {
		t.Fatalf("oversized attach = %v, want ErrConnectorTooLarge", err)
	}
	entries, err := os.ReadDir(filepath.Join(instanceRoot(config), draftFilesDir(id)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("a refused attachment left files behind: %v", entries)
	}
	added, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if len(added.Attachments) != 1 || added.Attachments[0].Size != 5 {
		t.Errorf("attachments = %+v, want notes.txt of 5 bytes", added.Attachments)
	}
	for index := range mailbox.MaxDraftAttachments - 1 {
		if _, err := attachTo(t, instance, config, id, fmt.Sprintf("f%02d.txt", index), strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := attachTo(t, instance, config, id, "overflow", strings.NewReader("x")); !errors.Is(err, ErrTooManyAttachments) {
		t.Errorf("attachment number %d = %v, want ErrTooManyAttachments", mailbox.MaxDraftAttachments+1, err)
	}
}

func TestAnAttachmentIsStoredUnderAnInternalName(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	added, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	file := added.Attachments[0].File
	if file == "" || file == "notes.txt" {
		t.Fatalf("stored file name = %q, want an internal name", file)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(id), file)); err != nil {
		t.Errorf("the stored file is missing: %v", err)
	}
}

func TestAFailedAttachReplaceKeepsTheOldContent(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	if _, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("old")); err != nil {
		t.Fatal(err)
	}
	root := instanceRoot(config)
	files := disk.OSFiles()
	var refused []string
	files.Rename = func(store *os.Root, oldname, newname string) error {
		if filepath.Base(newname) == id+".json" {
			refused = append(refused, newname)
			return errors.New("disk full")
		}
		return store.Rename(oldname, newname)
	}
	box := &account{root: root, guards: newGuardTable(0), files: files}
	if _, err := box.drafting().attachFile(id, "notes.txt", strings.NewReader("new")); err == nil {
		t.Fatal("a failed save reported success")
	}
	if len(refused) != 1 || filepath.Base(refused[0]) != id+".json" {
		t.Fatalf("the injected failure hit %v, want the draft file alone", refused)
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: id})
	if err != nil {
		t.Fatal(err)
	}
	got := decoded[mailbox.Draft](t, read.Data)
	if len(got.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want the old one", got.Attachments)
	}
	kept, err := os.ReadFile(filepath.Join(root, draftFilesDir(id), got.Attachments[0].File))
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != "old" {
		t.Errorf("the attachment reads %q, want the old content", kept)
	}
	entries, err := os.ReadDir(filepath.Join(root, draftFilesDir(id)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("a failed replace left %d files, want only the old one", len(entries))
	}
}

func TestAnAttachmentStreamIsReadOutsideTheMailboxLock(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	source := &gatedReader{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader("hello")}
	attached := make(chan error, 1)
	go func() {
		_, err := attachTo(t, instance, config, id, "slow.txt", source)
		attached <- err
	}()
	<-source.started
	written := make(chan error, 1)
	go func() {
		_, err := writeDraft(t, instance, config, map[string]string{paramID: id, paramSubject: "while staging"})
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Errorf("write while a stream is being staged = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a write waited for an attachment stream: the stream is read under the mailbox lock")
	}
	close(source.release)
	if err := <-attached; err != nil {
		t.Fatal(err)
	}
}

func TestADetachedFileIsSweptByTheNextWrite(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	if _, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	detached, err := runDraftOp(t, instance, config, operationDetach, map[string]string{paramID: id, paramAttachmentName: "notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[mailbox.Draft](t, detached.Data); len(got.Attachments) != 0 {
		t.Errorf("attachments after detach = %+v", got.Attachments)
	}
	if _, err = runDraftOp(t, instance, config, operationDetach, map[string]string{paramID: id, paramAttachmentName: "notes.txt"}); !errors.Is(err, ErrNoAttachment) {
		t.Errorf("detach of a missing attachment = %v, want ErrNoAttachment", err)
	}
	createDraft(t, instance, config, map[string]string{paramID: id, paramSubject: "after detach"})
	entries, err := os.ReadDir(filepath.Join(instanceRoot(config), draftFilesDir(id)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the detached file survived the next write: %v", entries)
	}
}

func TestDiscardRemovesTheDraftAndItsAttachments(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	if _, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDiscard, map[string]string{paramID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: id}); !errors.Is(err, ErrNoDraft) {
		t.Errorf("draft-read after discard = %v, want ErrNoDraft", err)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(id))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the attachments of a discarded draft are still stored: %v", err)
	}
}

func TestStageAttachmentRefusesAStreamOverTheCapItself(t *testing.T) {
	_, _, config, _ := seededMailbox(t)
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	const identifier = "0123abcd"
	_, stageErr := lib.StageAttachment(identifier, io.LimitReader(zeroes{}, mailbox.MaxAttachmentBytes+1))
	if !errors.Is(stageErr, contracts.ErrConnectorTooLarge) {
		t.Fatalf("stageAttachment over the cap = %v, want ErrConnectorTooLarge", stageErr)
	}
	entries, readErr := os.ReadDir(filepath.Join(instanceRoot(config), draftFilesDir(identifier)))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Errorf("an attachment over the cap left files behind: %v", entries)
	}
}

func TestAnOversizedCopyThatCannotBeRemovedReportsBothErrors(t *testing.T) {
	_, _, config, _ := seededMailbox(t)
	removeErr := errors.New("the copy is held open")
	files := disk.OSFiles()
	files.Remove = func(*os.Root, string) error { return removeErr }
	lib, err := openLibraryWith(instanceRoot(config), files)
	if err != nil {
		t.Fatal(err)
	}
	_, stageErr := lib.StageAttachment("0123abcd", io.LimitReader(zeroes{}, mailbox.MaxAttachmentBytes+1))
	if !errors.Is(stageErr, contracts.ErrConnectorTooLarge) || !errors.Is(stageErr, removeErr) {
		t.Fatalf("StageAttachment = %v, want ErrConnectorTooLarge joined with the failed removal", stageErr)
	}
}

func TestAnInterruptedAttachmentCopyLeavesNoCopy(t *testing.T) {
	_, _, config, _ := seededMailbox(t)
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	const identifier = "0123abcd"
	linkErr := errors.New("the link dropped mid-copy")
	_, stageErr := lib.StageAttachment(identifier, io.MultiReader(strings.NewReader("notes"), iotest.ErrReader(linkErr)))
	if !errors.Is(stageErr, linkErr) {
		t.Fatalf("StageAttachment over a broken stream = %v, want the read error", stageErr)
	}
	entries, readErr := os.ReadDir(filepath.Join(instanceRoot(config), draftFilesDir(identifier)))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Errorf("an interrupted copy left files behind: %v", entries)
	}
}

func TestADiscardStoppedAfterTheAttachmentsNeverClaimsNothingChanged(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	draft := createDraft(t, instance, config, map[string]string{paramReply: "m1"})
	if _, err := attachTo(t, instance, config, draft.ID, "notes.txt", strings.NewReader("notes")); err != nil {
		t.Fatal(err)
	}
	root := instanceRoot(config)
	stored := filepath.Join(root, draftFile(draft.ID))
	stuck := func(target *account) *library {
		target.files.RemoveTree = func(store *os.Root, files string) error {
			return errors.Join(os.RemoveAll(filepath.Join(store.Name(), files)), os.Remove(stored), os.MkdirAll(filepath.Join(stored, "held"), 0o700))
		}
		return target.draftStore()
	}
	box := &account{root: root, guards: newGuardTable(0), files: disk.OSFiles()}
	_, err := discard(stuck)(t.Context(), box, draftCall(t, config, map[string]string{paramID: draft.ID}))
	if err == nil {
		t.Fatal("discard succeeded although the draft file could not be removed")
	}
	if _, statErr := os.Stat(filepath.Join(root, draftFilesDir(draft.ID))); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the attachments are still there, the test proves nothing: %v", statErr)
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("discard stopped after the attachments were removed = %v, want no claim that nothing changed", err)
	}
}

func TestAFailedDiscardKeepsTheDraftSoItCanBeRetried(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	draft := createDraft(t, instance, config, map[string]string{paramReply: "m1"})
	if _, err := attachTo(t, instance, config, draft.ID, "notes.txt", strings.NewReader("notes")); err != nil {
		t.Fatal(err)
	}
	root := instanceRoot(config)
	locked := func(target *account) *library {
		target.files.RemoveTree = func(*os.Root, string) error { return errors.New("attachments are locked") }
		return target.draftStore()
	}
	box := &account{root: root, guards: newGuardTable(0), files: disk.OSFiles()}
	_, err := discard(locked)(t.Context(), box, draftCall(t, config, map[string]string{paramID: draft.ID}))
	if err == nil {
		t.Fatal("discard succeeded although the attachments could not be removed")
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("discard stopped while removing the attachments = %v, want no claim that nothing changed", err)
	}
	if _, err := draftStore(root).Draft(draft.ID); err != nil {
		t.Fatalf("draft after a failed discard = %v, want it kept", err)
	}
	for _, identifier := range []string{"absent", "../absent"} {
		if _, err := discard(locked)(t.Context(), box, draftCall(t, config, map[string]string{paramID: identifier})); !errors.Is(err, contracts.ErrConnectorUnsent) {
			t.Errorf("discard of %q refused before the removal = %v, want it marked ErrConnectorUnsent", identifier, err)
		}
	}
	if err := draftStore(root).DiscardDraft(draft.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := draftStore(root).Draft(draft.ID); !errors.Is(err, ErrNoDraft) {
		t.Errorf("draft after the retry = %v, want ErrNoDraft", err)
	}
}

func TestAttachingToAnUnknownDraftCreatesNoFilesDirectory(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	unknown, err := newDraftID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := attachTo(t, instance, config, unknown, "notes.txt", strings.NewReader("notes")); !errors.Is(err, ErrNoDraft) {
		t.Fatalf("attach = %v, want ErrNoDraft", err)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(unknown))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("files directory for an unknown draft: stat = %v, want it absent", err)
	}
}

func TestADraftDiscardedDuringTheCopyLeavesNoFilesDirectory(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	root := instanceRoot(config)
	reader := &gatedReader{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader("notes")}
	result := make(chan error, 1)
	go func() {
		_, err := attachTo(t, instance, config, id, "notes.txt", reader)
		result <- err
	}()
	<-reader.started
	if err := os.Remove(filepath.Join(root, draftFile(id))); err != nil {
		t.Fatal(err)
	}
	close(reader.release)
	if err := <-result; !errors.Is(err, ErrNoDraft) {
		t.Fatalf("attach = %v, want ErrNoDraft", err)
	}
	if _, err := os.Stat(filepath.Join(root, draftFilesDir(id))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("files directory after the draft vanished: stat = %v, want it absent", err)
	}
}

func TestAStaleCopyIsSweptAndAFreshOneKept(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	dir := filepath.Join(instanceRoot(config), draftFilesDir(id))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, draftCopyPrefix+"stale")
	fresh := filepath.Join(dir, draftCopyPrefix+"fresh")
	for _, path := range []string{stale, fresh} {
		if err := os.WriteFile(path, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * staleCopyAge)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: id, paramRecipients: "bob@partner.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale copy: stat = %v, want it swept", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh copy: stat = %v, want it kept", err)
	}
}

func TestAnOrphanDirectoryDoesNotBlockWritesAndGoesOnceEmptied(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	orphan := filepath.Join(instanceRoot(config), draftFilesDir(id), "orphan")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(orphan, "left.bin")
	if err := os.WriteFile(content, []byte("left"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: id, paramRecipients: "bob@partner.test"}); err != nil {
		t.Fatalf("write with an orphan directory = %v, want it to succeed", err)
	}
	if err := os.Remove(content); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: id, paramRecipients: "carol@partner.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan directory after the next write: stat = %v, want it removed", err)
	}
}

func TestAnEncodedDisplayNameReplyKeepsOneValidRecipient(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("m3", "=?utf-8?q?Dupont=2C_Jean?= <a@b.example>", "Hi", "body", []string{"INBOX"}, syncWhen()))
	instance, _, config, _ := mailboxWith(t, fake)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m3"})
	addresses, err := mail.ParseAddressList(reply.To)
	if err != nil {
		t.Fatalf("to = %q: %v", reply.To, err)
	}
	if len(addresses) != 1 || addresses[0].Address != "a@b.example" {
		t.Errorf("to = %q, want the single address a@b.example", reply.To)
	}
	if err := validateDraft(reply); err != nil {
		t.Errorf("validate = %v", err)
	}
}

func TestAnUnparsableCopyListIsRefusedAsCopyRecipients(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	broken := gmailMessage("m9", "Alice <alice@partner.test>", "Broken", "body", []string{"INBOX"}, syncWhen())
	broken.Payload.Headers[1].Value = "not an address <<<"
	fake.add(broken)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	_, err := writeDraft(t, instance, config, map[string]string{paramReply: "m9", paramAll: allRecipientsValue, paramRecipients: "bob@partner.test"})
	if !errors.Is(err, ErrCopyRecipients) {
		t.Fatalf("copies of an unparsable recipient list = %v, want ErrCopyRecipients", err)
	}
}

func TestAGivenEmptyFieldClearsAndAnAbsentOneKeeps(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	created := createDraft(t, instance, config, map[string]string{paramSubject: "hello", paramBody: "text"})
	kept, err := writeDraft(t, instance, config, map[string]string{paramID: created.ID, paramBody: "edited"})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Subject != "hello" {
		t.Errorf("subject after an edit without it = %q, want it kept", kept.Subject)
	}
	cleared, err := writeDraft(t, instance, config, map[string]string{paramID: created.ID, paramSubject: ""})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Subject != "" {
		t.Errorf("subject after an empty value = %q, want it cleared", cleared.Subject)
	}
	if cleared.Body != "edited" {
		t.Errorf("body after an edit of another field = %q, want it kept", cleared.Body)
	}
}

func TestReplyToAllNeverCopiesTheOperatorOrTheSender(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	crowd := gmailMessage("m8", "Alice <alice@partner.test>", "Crowd", "body", []string{"INBOX"}, syncWhen())
	crowd.Payload.Headers[1].Value = "me@example.test, bob@partner.test"
	crowd.Payload.Headers = append(crowd.Payload.Headers, header{Name: "Cc", Value: "carol@partner.test"})
	fake.add(crowd)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m8", paramAll: allRecipientsValue})
	if reply.Cc != "<bob@partner.test>, <carol@partner.test>" {
		t.Errorf("copies of a reply to all = %q, want the other recipients only", reply.Cc)
	}
}

func TestAReplyToAMessageWeSentTargetsItsRecipients(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	sent := gmailMessage("m6", "Me <me@example.test>", "Sent", "body", []string{"SENT"}, syncWhen())
	sent.Payload.Headers[1].Value = "bob@partner.test"
	fake.add(sent)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m6"})
	if reply.To != "<bob@partner.test>" {
		t.Errorf("reply to a message we sent = %q, want its recipient and not ourselves", reply.To)
	}
}

func TestReplyToAllToTheRecipientOfAMessageWeSentDoesNotCopyIt(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	sent := gmailMessage("m5", "Me <me@example.test>", "Sent", "body", []string{"SENT"}, syncWhen())
	sent.Payload.Headers[1].Value = "bob@partner.test, carol@partner.test"
	fake.add(sent)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m5", paramAll: allRecipientsValue, paramRecipients: "bob@partner.test"})
	if reply.Cc != "<carol@partner.test>" {
		t.Errorf("copies = %q, want the other recipient without the addressed one", reply.Cc)
	}
}
