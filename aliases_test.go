package mail

import (
	"errors"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	teamAlias    = "team@example.test"
	salesAlias   = "sales@other.test"
	pendingAlias = "pending@example.test"
)

func sendAsEntries(entries ...map[string]any) []map[string]any {
	return entries
}

func primaryEntry() map[string]any {
	return map[string]any{"sendAsEmail": fakeAddress, "isPrimary": true}
}

func aliasEntry(address, name, verification string, isDefault bool) map[string]any {
	return map[string]any{"sendAsEmail": address, "displayName": name, "isDefault": isDefault, "verificationStatus": verification}
}

func messageTo(raw rawMessage, to string) rawMessage {
	for index := range raw.Payload.Headers {
		if raw.Payload.Headers[index].Name == "To" {
			raw.Payload.Headers[index].Value = to
		}
	}
	return raw
}

func aliasedMailbox(t *testing.T, entries ...map[string]any) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	fake.sendAs = entries
	instance, connector, config, fake := mailboxWith(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	return instance, connector, config, fake
}

func TestTheSyncKeepsKnownAliasesWhenTheAliasReadFails(t *testing.T) {
	instance, connector, config, fake := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	fake.mu.Lock()
	fake.sendAsFailing = true
	fake.mu.Unlock()
	fake.add(gmailMessage("m9", "Alice <alice@partner.test>", "Nouveau", "body", []string{"INBOX"}, syncWhen()))
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("a failed alias read is not visible in the pass result")
	}
	listed, err := runDraftOp(t, instance, config, operationAliases, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]Alias](t, listed.Data); len(got) != 2 {
		t.Fatalf("aliases = %+v, want the known aliases kept", got)
	}
	if !slices.Contains(storedIDs(t, config), "m9") {
		t.Fatal("a failed alias read stopped the message sync")
	}
}

func TestTheAliasesOperationHidesExcludedDomains(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "accepted", false), aliasEntry(salesAlias, "", "accepted", false))
	instance, connector, config, fake := mailboxWith(t, fake, "other.test")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	listed, err := runDraftOp(t, instance, config, operationAliases, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := decoded[[]Alias](t, listed.Data)
	if len(got) != 2 || slices.ContainsFunc(got, func(alias Alias) bool { return alias.Address == salesAlias }) {
		t.Fatalf("aliases = %+v, want the excluded domain hidden", got)
	}
}

func TestAVerifiedAliasIsKeptAsSenderWithItsDisplayNameEncoded(t *testing.T) {
	instance, _, config, _ := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "Équipe Achat", "accepted", false))
	created := createDraft(t, instance, config, map[string]string{paramFrom: teamAlias, paramRecipients: "alice@partner.test"})
	parsed, err := mail.ParseAddress(created.From)
	if err != nil {
		t.Fatalf("from = %q does not parse: %v", created.From, err)
	}
	if parsed.Address != teamAlias || parsed.Name != "Équipe Achat" {
		t.Errorf("from = %+v, want the alias with its display name", parsed)
	}
}

func TestTheMailboxSenderIgnoresTheRequestedDisplayName(t *testing.T) {
	named := primaryEntry()
	named["displayName"] = "Direction"
	cases := []struct {
		name    string
		primary map[string]any
		want    string
	}{
		{"no name held by Gmail", primaryEntry(), fakeAddress},
		{"name held by Gmail", named, `"Direction" <` + fakeAddress + ">"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			instance, _, config, _ := aliasedMailbox(t, test.primary)
			created := createDraft(t, instance, config, map[string]string{paramFrom: `"ceo@corp.test" <` + fakeAddress + ">", paramRecipients: "alice@partner.test"})
			if created.From != test.want {
				t.Errorf("from = %q, want %q", created.From, test.want)
			}
		})
	}
}

func TestAnUnverifiedOrUnknownSenderIsRefused(t *testing.T) {
	instance, _, config, _ := aliasedMailbox(t, primaryEntry(), aliasEntry(pendingAlias, "", "pending", false))
	for _, from := range []string{pendingAlias, "stranger@elsewhere.test"} {
		if _, err := writeDraft(t, instance, config, map[string]string{paramFrom: from, paramRecipients: "alice@partner.test"}); !errors.Is(err, ErrUnknownSender) {
			t.Errorf("from %s = %v, want ErrUnknownSender", from, err)
		}
	}
}

func TestAnExcludedAliasIsNotChoosable(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(salesAlias, "", "accepted", false))
	instance, connector, config, fake := mailboxWith(t, fake, "other.test")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDraft(t, instance, config, map[string]string{paramFrom: salesAlias, paramRecipients: "alice@partner.test"}); !errors.Is(err, ErrUnknownSender) {
		t.Errorf("excluded alias = %v, want ErrUnknownSender", err)
	}
}

func TestAnUnsetSenderIsTheDefaultAlias(t *testing.T) {
	instance, _, config, _ := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "", "accepted", true))
	created := createDraft(t, instance, config, map[string]string{paramRecipients: "alice@partner.test"})
	if created.From != teamAlias {
		t.Errorf("from = %q, want the default alias %s", created.From, teamAlias)
	}
}

func TestAReplyIsSentFromTheAliasThatReceivedTheMessage(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	fake.add(messageTo(gmailMessage("m2", "Alice <alice@partner.test>", "Question", "body", []string{"INBOX"}, syncWhen()), "Team <"+teamAlias+">"))
	instance, connector, config, fake := mailboxWith(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	created := createDraft(t, instance, config, map[string]string{paramReply: "m2", paramBody: "réponse"})
	parsed, err := mail.ParseAddress(created.From)
	if err != nil || parsed.Address != teamAlias {
		t.Errorf("from = %q, want the alias %s that received the message", created.From, teamAlias)
	}
	if strings.Contains(created.To, teamAlias) || !strings.Contains(created.To, "alice@partner.test") {
		t.Errorf("to = %q, want Alice and never the alias", created.To)
	}
}

func TestAReplyToAllNeverCopiesTheAliasOrTheMailbox(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	raw := gmailMessage("m3", "Alice <alice@partner.test>", "Réunion", "body", []string{"INBOX"}, syncWhen())
	for index := range raw.Payload.Headers {
		if raw.Payload.Headers[index].Name == "To" {
			raw.Payload.Headers[index].Value = fakeAddress + ", " + teamAlias
		}
	}
	raw.Payload.Headers = append(raw.Payload.Headers, header{Name: "Cc", Value: "carol@partner.test, Carol <Carol@partner.test>"})
	fake.add(raw)
	instance, connector, config, fake := mailboxWith(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	created := createDraft(t, instance, config, map[string]string{paramReply: "m3", paramAll: allRecipientsValue})
	if created.Cc != "<carol@partner.test>" {
		t.Errorf("cc = %q, want Carol once, without the mailbox or its alias", created.Cc)
	}
}

func TestAScheduledMessageWhoseAliasIsNoLongerVerifiedReturnsToTheDrafts(t *testing.T) {
	instance, connector, config, fake := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	draft := createDraft(t, instance, config, map[string]string{paramFrom: teamAlias, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "corps"})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatalf("send = %v", err)
	}
	fake.mu.Lock()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "rejected", false))
	fake.mu.Unlock()
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if fake.sendAttempts() != 0 {
		t.Fatalf("sends = %d, want no message sent from an unverified alias", fake.sendAttempts())
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Key != keyNoticeRefused {
		t.Fatalf("notices = %+v, want one refused notice", notices)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the message is not back in the drafts: %v", err)
	}
}

func TestAnAliasOnAnotherDomainMakesItsRecipientsExternal(t *testing.T) {
	alerts := mailbox.DraftAlerts(mailbox.Draft{From: salesAlias, To: "bob@other.test"}, fakeAddress)
	if !slices.ContainsFunc(alerts, func(item mailbox.Alert) bool { return item.Code == mailbox.AlertExternalRecipient }) {
		t.Errorf("alerts = %+v, want the recipient flagged external for the other domain", alerts)
	}
	if alerts := mailbox.DraftAlerts(mailbox.Draft{From: salesAlias, To: "carol@example.test"}, fakeAddress); !slices.ContainsFunc(alerts, func(item mailbox.Alert) bool { return item.Code == mailbox.AlertExternalRecipient }) {
		t.Errorf("alerts = %+v, want a colleague on the mailbox domain flagged when sent from another domain", alerts)
	}
	if alerts := mailbox.DraftAlerts(mailbox.Draft{From: fakeAddress, To: "bob@example.test"}, fakeAddress); slices.ContainsFunc(alerts, func(item mailbox.Alert) bool { return item.Code == mailbox.AlertExternalRecipient }) {
		t.Errorf("alerts = %+v, want no external recipient for a colleague on the mailbox domain", alerts)
	}
}

func TestAReplyNeverAddressesAnOwnAlias(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	fake.add(gmailMessage("m4", "Team <"+teamAlias+">", "Suivi", "body", []string{"INBOX"}, syncWhen()))
	instance, connector, config, fake := mailboxWith(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	created, err := writeDraft(t, instance, config, map[string]string{paramReply: "m4"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(created.To, teamAlias) {
		t.Errorf("to = %q, want the alias removed from the reply target", created.To)
	}
}

func queuedFrom(t *testing.T, sender string) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	instance, connector, config, fake := aliasedMailbox(t, primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	draft := createDraft(t, instance, config, map[string]string{paramFrom: sender, paramRecipients: "alice@partner.test", paramSubject: "Bonjour", paramBody: "corps"})
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	fake.mu.Lock()
	fake.sendAsFailing = true
	fake.mu.Unlock()
	return instance, connector, config, fake
}

func TestAMessageFromTheMailboxAddressLeavesWithoutReadingTheAliases(t *testing.T) {
	_, connector, config, fake := queuedFrom(t, fakeAddress)
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("the failed alias read of the pass is not visible")
	}
	if fake.sendAttempts() != 1 {
		t.Errorf("sends = %d, want the message sent although the aliases cannot be read", fake.sendAttempts())
	}
}

func TestAMessageFromAnAliasStaysQueuedWhenTheAliasesCannotBeRead(t *testing.T) {
	instance, connector, config, fake := queuedFrom(t, teamAlias)
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("the failed alias read is not visible")
	}
	if fake.sendAttempts() != 0 {
		t.Errorf("sends = %d, want none from an alias that could not be checked", fake.sendAttempts())
	}
	listed, err := runDraftOp(t, instance, config, operationOutbox, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[outboxListing](t, listed.Data); len(got.Entries) != 1 || got.Entries[0].State != outboxQueued {
		t.Errorf("outbox = %+v, want the message still queued", got.Entries)
	}
}

func TestAReplyToAMessageYouSentGoesToItsRecipientsFromTheSameAlias(t *testing.T) {
	fake := newFakeGmail()
	fake.sendAs = sendAsEntries(primaryEntry(), aliasEntry(teamAlias, "", "accepted", false))
	raw := messageTo(gmailMessage("m5", "Team <"+teamAlias+">", "Devis", "body", []string{"SENT"}, syncWhen()), "alice@partner.test")
	raw.Payload.Headers = append(raw.Payload.Headers, header{Name: "Cc", Value: "carol@partner.test, " + fakeAddress})
	fake.add(raw)
	instance, connector, config, fake := mailboxWith(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	created := createDraft(t, instance, config, map[string]string{paramReply: "m5", paramAll: allRecipientsValue})
	if got := mailbox.AddressesIn(created.To); !slices.Equal(got, []string{"alice@partner.test"}) {
		t.Errorf("to = %q, want the recipient of the message you sent", created.To)
	}
	if got := mailbox.AddressesIn(created.Cc); !slices.Equal(got, []string{"carol@partner.test"}) {
		t.Errorf("cc = %q, want Carol alone", created.Cc)
	}
	if got := mailbox.AddressesIn(created.From); !slices.Equal(got, []string{teamAlias}) {
		t.Errorf("from = %q, want the alias that sent the message", created.From)
	}
}
