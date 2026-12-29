package mail

import (
	"encoding/json"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func outboxListingOf(t *testing.T, instance *connector.Instance, config connector.Config) mailbox.OutgoingListing {
	t.Helper()
	output, err := instance.Run(t.Context(), operationOutbox, connector.OperationCall{Target: config.Instance, Values: map[string]string{paramMailbox: "INBOX"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(output.Data)
	if err != nil {
		t.Fatal(err)
	}
	var listing mailbox.OutgoingListing
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	return listing
}

func entryOf(t *testing.T, listing mailbox.OutgoingListing, id string) mailbox.OutgoingEntry {
	t.Helper()
	for _, entry := range listing.Entries {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("no outbox entry %s in %+v", id, listing.Entries)
	return mailbox.OutgoingEntry{}
}

func TestTheOutboxShowsEveryRecipientIncludingBcc(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramBcc: "carol@partner.test", paramSubject: "Bonjour", paramBody: "Corps",
	})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: "external_recipient"}); err != nil {
		t.Fatalf("send = %v", err)
	}
	entry := entryOf(t, outboxListingOf(t, instance, config), draft.ID)
	if entry.Recipients != "alice@partner.test, carol@partner.test" {
		t.Fatalf("recipients = %q, want To and Bcc", entry.Recipients)
	}
	if entry.Subject != "Bonjour" {
		t.Fatalf("subject = %q, want Bonjour", entry.Subject)
	}
}

func TestAnExcludedMessageShowsOnlyItsIDAndState(t *testing.T) {
	instance, conn, config, fake := outboxFixture(t)
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramBcc: "carol@partner.test", paramSubject: "Secret", paramBody: "Corps",
	})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: "external_recipient"}); err != nil {
		t.Fatalf("send = %v", err)
	}
	excluding := config
	excluding.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "partner.test"}}
	excluded, err := conn.Build(t.Context(), excluding, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := excluded.Close(); err != nil {
			t.Error(err)
		}
	})
	entry := entryOf(t, outboxListingOf(t, excluded, excluding), draft.ID)
	if entry.Recipients != "" || entry.Subject != "" {
		t.Fatalf("excluded entry shows recipients %q and subject %q", entry.Recipients, entry.Subject)
	}
	if entry.State != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued", entry.State)
	}
}

func TestTheOutboxTextListsTheRecipientsOfEachLine(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := outboxText(testView(t, mailbox.OutgoingListing{Entries: []mailbox.OutgoingEntry{
		{ID: "a1", State: mailbox.OutgoingQueued, Departs: when, Recipients: "alice@partner.test, carol@partner.test", Subject: "Bonjour"},
		{ID: "a2", State: mailbox.OutgoingBlocked},
	}}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "a1  mail.outbox.state.queued map[]  2026-01-02T03:04:05Z  alice@partner.test, carol@partner.test  Bonjour\na2  mail.outbox.state.blocked map[]"
	if text != want {
		t.Fatalf("outbox text = %q, want %q", text, want)
	}
}

func TestAnEmptyOutboxSaysSo(t *testing.T) {
	text, err := outboxText(testView(t, mailbox.OutgoingListing{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if text != "mail.outbox.empty map[Mailbox:work]" {
		t.Fatalf("empty outbox text = %q", text)
	}
}
