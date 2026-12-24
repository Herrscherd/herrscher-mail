package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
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
		Paths:  map[string]contracts.ScopedPath{paramFolder: mustPath(t, folderDrafts)},
	}
}

func writeDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) (Draft, error) {
	t.Helper()
	output, err := instance.Run(context.Background(), operationDraft, draftCall(t, config, values))
	if err != nil {
		return Draft{}, err
	}
	return decoded[Draft](t, output.Data), nil
}

func runDraftOp(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, name string, values map[string]string) (contracts.OperationOutput, error) {
	t.Helper()
	return instance.Run(context.Background(), name, draftCall(t, config, values))
}

func attachTo(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id, name string, source io.Reader) (Draft, error) {
	t.Helper()
	call := draftCall(t, config, map[string]string{paramID: id, paramAttachmentName: name})
	call.Sources = map[string]io.Reader{paramFile: source}
	call.MaxBytes = maxAttachmentBytes
	output, err := instance.Run(context.Background(), operationAttach, call)
	if err != nil {
		return Draft{}, err
	}
	return decoded[Draft](t, output.Data), nil
}

func seededMailbox(t *testing.T, excluded ...string) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	fake.add(gmailMessage("m1", "Alice <alice@partner.test>", "Hello", "body", []string{"INBOX"}, syncWhen()))
	var connector *contracts.Connector
	var config contracts.ConnectorConfig
	if len(excluded) > 0 {
		connector, config = mailboxConfigExcluding(t, fake, excluded[0])
	} else {
		connector, config = mailboxConfig(t, fake)
	}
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

func createDraft(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) Draft {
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
	if got := decoded[Draft](t, read.Data); got.Body != "text" {
		t.Errorf("draft-read body = %q, want text", got.Body)
	}
}

func TestAnExplicitIdNeedsAnExistingDraft(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	if _, err := writeDraft(t, instance, config, map[string]string{paramID: "absent", paramSubject: "x"}); !errors.Is(err, ErrNoDraft) {
		t.Errorf("write with an unknown id = %v, want ErrNoDraft", err)
	}
}

func TestAnUnreadableDraftIsKeptAsItIs(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	path := filepath.Join(instanceRoot(config), draftFile("d2"))
	if err := os.MkdirAll(filepath.Dir(path), storeDirMode); err != nil {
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
	if _, err := runDraftOp(t, instance, config, operationDiscard, map[string]string{paramID: "d2"}); !errors.Is(err, ErrUnreadableDraft) {
		t.Errorf("discard of a corrupt draft = %v, want ErrUnreadableDraft", err)
	}
	if _, err := runDraftOp(t, instance, config, operationDrafts, nil); !errors.Is(err, ErrUnreadableDraft) {
		t.Errorf("drafts with a corrupt draft = %v, want ErrUnreadableDraft", err)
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

func TestSyncAndEvictionLeaveDraftsAndTheirAttachmentsAlone(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	created := createDraft(t, instance, config, map[string]string{paramSubject: "keep"})
	if _, err := attachTo(t, instance, config, created.ID, "notes.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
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
	for _, path := range []string{draftFile(created.ID), filepath.Join(draftFilesDir(created.ID), "notes.txt")} {
		if _, statErr := os.Stat(filepath.Join(root, path)); statErr != nil {
			t.Errorf("%s was touched by sync or eviction: %v", path, statErr)
		}
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[Draft](t, read.Data); got.Subject != "keep" || len(got.Attachments) != 1 {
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
	if reply.To != "Alice <alice@partner.test>" || reply.Cc != "me@example.test" {
		t.Errorf("recipients = To %q, Cc %q", reply.To, reply.Cc)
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
		{"subject too large", map[string]string{paramSubject: strings.Repeat("s", maxFieldBytes+1)}, ErrFieldTooLarge},
		{"body too large", map[string]string{paramBody: strings.Repeat("b", maxDraftBody+1)}, ErrBodyTooLarge},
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
	oversized := io.LimitReader(zeroes{}, maxAttachmentBytes+1)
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
	for index := range maxDraftAttachments - 1 {
		if _, err := attachTo(t, instance, config, id, fmt.Sprintf("f%02d.txt", index), strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := attachTo(t, instance, config, id, "overflow", strings.NewReader("x")); !errors.Is(err, ErrTooManyAttachments) {
		t.Errorf("attachment number %d = %v, want ErrTooManyAttachments", maxDraftAttachments+1, err)
	}
}

func TestDetachAndDiscardRemoveTheirFiles(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	if _, err := attachTo(t, instance, config, id, "notes.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	detached, err := runDraftOp(t, instance, config, operationDetach, map[string]string{paramID: id, paramAttachmentName: "notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[Draft](t, detached.Data); len(got.Attachments) != 0 {
		t.Errorf("attachments after detach = %+v", got.Attachments)
	}
	if _, err := os.Stat(filepath.Join(instanceRoot(config), draftFilesDir(id), "notes.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the detached file is still stored: %v", err)
	}
	if _, err := runDraftOp(t, instance, config, operationDetach, map[string]string{paramID: id, paramAttachmentName: "notes.txt"}); !errors.Is(err, ErrNoAttachment) {
		t.Errorf("detach of a missing attachment = %v, want ErrNoAttachment", err)
	}
	if _, err := runDraftOp(t, instance, config, operationDiscard, map[string]string{paramID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: id}); !errors.Is(err, ErrNoDraft) {
		t.Errorf("draft-read after discard = %v, want ErrNoDraft", err)
	}
}

func TestStoreAttachmentRefusesAStreamOverTheCapItself(t *testing.T) {
	_, _, config, _ := seededMailbox(t)
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	const identifier = "0123abcd"
	_, storeErr := lib.storeAttachment(identifier, "big.bin", io.LimitReader(zeroes{}, maxAttachmentBytes+1))
	if !errors.Is(storeErr, contracts.ErrConnectorTooLarge) {
		t.Fatalf("storeAttachment over the cap = %v, want ErrConnectorTooLarge", storeErr)
	}
	entries, readErr := os.ReadDir(filepath.Join(instanceRoot(config), draftFilesDir(identifier)))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Errorf("an attachment over the cap left files behind: %v", entries)
	}
}
