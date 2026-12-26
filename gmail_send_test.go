package mail

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheSendURLUsesTheUploadPath(t *testing.T) {
	got := sendURL("https://gmail.googleapis.com/gmail/v1/users/me")
	want := "https://gmail.googleapis.com/upload/gmail/v1/users/me/messages/send?uploadType=multipart"
	if got != want {
		t.Fatalf("sendURL = %q, want %q", got, want)
	}
}

func TestTheSendLimitIsReportedWithItsSizeAndLimit(t *testing.T) {
	if err := sendableSize(maxSendBytes); err != nil {
		t.Fatalf("a message at the limit = %v, want nil", err)
	}
	err := sendableSize(maxSendBytes + 1)
	var tooLarge messageTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("sendableSize = %v, want messageTooLargeError", err)
	}
	if tooLarge.size != maxSendBytes+1 || tooLarge.limit != maxSendBytes {
		t.Errorf("messageTooLargeError = %+v, want size %d and limit %d", tooLarge, maxSendBytes+1, maxSendBytes)
	}
}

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

func TestARedirectIsNeverFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, pathMessageSend) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		elsewhere.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := gmailClient{base: server.URL + "/users/me", http: server.Client(), token: "token"}
	err := client.sendMessage(context.Background(), "", []byte("raw"))
	if err == nil {
		t.Fatal("a redirect was taken as a success")
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("a redirect after the request left is reported as never sent: %v", err)
	}
	if got := elsewhere.Load(); got != 0 {
		t.Errorf("the redirect target was requested %d times", got)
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
