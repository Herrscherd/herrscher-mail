package mail

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestAnOversizeMessageIsRefusedBeforeItIsQueued(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "bob@partner.test", paramSubject: "Gros", paramBody: "Corps",
	})
	accept := map[string]string{paramID: draft.ID, paramAccept: "external_recipient"}
	for _, name := range []string{"one.bin", "two.bin"} {
		if _, err := attachTo(t, instance, config, draft.ID, name, bytes.NewReader(make([]byte, 20<<20))); err != nil {
			t.Fatalf("attach %s = %v", name, err)
		}
	}
	_, err := runDraftOp(t, instance, config, operationSend, accept)
	var tooLarge messageTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("send = %v, want messageTooLargeError", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want empty after a refusal", states)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
}

func TestALargeAttachmentGoesThroughTheUploadPath(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Pièce", paramBody: "Corps",
	})
	if _, err := attachTo(t, instance, config, draft.ID, "big.bin", bytes.NewReader(make([]byte, 6<<20))); err != nil {
		t.Fatalf("attach = %v", err)
	}
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: "external_recipient"}); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want one", got)
	}
	if size := len(fake.sends[0]); size < 6<<20 {
		t.Errorf("the message uploaded is %d bytes, want the 6 MiB attachment inside", size)
	}
	if state := recordOf(t, config, draft.ID).State; state != mailbox.OutgoingSent {
		t.Errorf("state = %q, want sent", state)
	}
}

func TestAReplyKeepsItsThreadAndAPlainDraftSendsNone(t *testing.T) {
	instance, connector, config, fake := seededMailbox(t)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "m1", paramFrom: fakeAddress})
	plain := queuedDraft(t, instance, config)
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: reply.ID, paramAccept: "external_recipient"}); err != nil {
		t.Fatalf("send of the reply = %v", err)
	}
	backdate(t, config, reply.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	backdate(t, config, plain.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if len(fake.threads) != 2 {
		t.Fatalf("threads = %q, want two sends", fake.threads)
	}
	if fake.threads[0] != "tm1" {
		t.Errorf("reply thread = %q, want tm1", fake.threads[0])
	}
	if fake.threads[1] != "" {
		t.Errorf("plain draft thread = %q, want none", fake.threads[1])
	}
}

func TestAnAttachmentLinkedOutsideTheDraftIsNotRead(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Lien", paramBody: "Corps",
	})
	attached, err := attachTo(t, instance, config, draft.ID, "notes.txt", strings.NewReader("contenu"))
	if err != nil {
		t.Fatalf("attach = %v", err)
	}
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err = os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(instanceRoot(config), draftFilesDir(draft.ID), attached.Attachments[0].File)
	if err = os.Remove(stored); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(secret, stored); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	_, err = runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: "external_recipient"})
	if !errors.Is(err, errBuildMessage) {
		t.Fatalf("send = %v, want the attachment refused as unbuildable", err)
	}
	if states := outboxStates(t, instance, config); len(states) != 0 {
		t.Fatalf("outbox = %v, want nothing queued", states)
	}
}

func TestABccAddressInAnExcludedDomainExcludesTheMessage(t *testing.T) {
	stored := readable(mailbox.Message{Bcc: "x@bank.example"})
	if !mustExclude(t, "bank.example").ExcludesMessage(stored) {
		t.Fatal("a stored Bcc address in an excluded domain does not exclude the message")
	}
}
