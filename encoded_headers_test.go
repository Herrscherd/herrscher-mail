package mail

import (
	"context"
	"encoding/base64"
	"net/mail"
	"slices"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	encodedDupont = "=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>"
	encodedRenee  = "=?UTF-8?Q?Ren=C3=A9e_Dupont=2C_Jean?= <jean@shop.example>"
)

func encodedWordB(text string) string {
	return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(text)) + "?="
}

func encodedMailbox(t *testing.T, excluded string, messages ...rawMessage) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	for i := range messages {
		fake.add(messages[i])
	}
	connector, config := mailboxConfigExcluding(t, fake, excluded)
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

func listedSummaries(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig) []summary {
	t.Helper()
	output, err := instance.Run(context.Background(), operationLs, ruleCall(config, nil))
	if err != nil {
		t.Fatal(err)
	}
	return decoded[[]summary](t, output.Data)
}

func TestAnEncodedDisplayNameIsStoredDecodedInTheListingAndTheSearch(t *testing.T) {
	message := gmailMessage("e1", encodedRenee, encodedWordB("Facture électricité"), "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	items := listedSummaries(t, instance, config)
	if len(items) != 1 || items[0].From != `"Renée Dupont, Jean" <jean@shop.example>` || items[0].Subject != "Facture électricité" {
		t.Fatalf("listing = %+v, want the decoded name and subject", items)
	}
	expectIDs(t, instance, config, map[string]string{paramQuery: "renee"}, "e1")
	expectIDs(t, instance, config, map[string]string{paramQuery: "électricité"}, "e1")
}

func TestAReplyToAnEncodedDisplayNameQuotesItOnce(t *testing.T) {
	message := gmailMessage("e1", encodedDupont, encodedWordB("Facture"), "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "e1"})
	if reply.To != `"Dupont, Jean" <jean@shop.example>` {
		t.Errorf("reply to = %q, want the decoded name quoted once", reply.To)
	}
	if reply.Subject != "Re: Facture" {
		t.Errorf("reply subject = %q, want the decoded subject", reply.Subject)
	}
}

func TestARuleReadsTheDecodedDisplayName(t *testing.T) {
	message := gmailMessage("e1", encodedRenee, "Plan", "corps", []string{"INBOX"}, ruleFuture())
	instance, connector, config, fake := encodedMailbox(t, "", message)
	if err := setRule(instance, config, "renee", "star", map[string]string{paramQuery: "renee"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("e1"); !slices.Contains(got, gmailStarred) {
		t.Fatalf("remote labels of e1 = %v, want STARRED from the decoded name", got)
	}
}

func TestAnEncodedNameCannotHideOrForgeAnExcludedDomain(t *testing.T) {
	cases := []struct {
		name   string
		from   string
		hidden bool
	}{
		{"excluded domain spelled in an encoded name", "=?UTF-8?Q?bank.example?= <jean@shop.example>", false},
		{"address spelled inside an encoded quoted name", `=?UTF-8?Q?=22_=3Cx@bank.example=3E?= <jean@shop.example>`, false},
		{"real excluded address behind an encoded name", "=?UTF-8?Q?Jean?= <jean@bank.example>", true},
		{"unparseable header with an excluded address", "=?X-UNKNOWN?Q?a=E9b?= <x@bank.example>", true},
		{"quoted local part that spells an excluded domain", `"x@bank.example, y"@shop.example`, false},
		{"quoted local part that hides an excluded domain", `"x@shop.example, y"@bank.example`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			message := gmailMessage("e1", tc.from, "Sujet", "corps", []string{"INBOX"}, syncWhen())
			instance, _, config, _ := encodedMailbox(t, "bank.example", message)
			want := []string{"e1"}
			if tc.hidden {
				want = nil
			}
			expectIDs(t, instance, config, map[string]string{paramQuery: "sujet"}, want...)
		})
	}
}

func TestAnEncodedWordWithAControlCharacterCannotAddALine(t *testing.T) {
	message := gmailMessage("e1", "=?UTF-8?Q?Dupont=0A=2C_Jean?= <jean@shop.example>", "=?UTF-8?Q?a=0Ab?=", "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	items := listedSummaries(t, instance, config)
	if len(items) != 1 || items[0].From != `"=?UTF-8?Q?Dupont=0A=2C_Jean?=" <jean@shop.example>` || items[0].Subject != "=?UTF-8?Q?a=0Ab?=" {
		t.Fatalf("listing = %+v, want the name and the subject kept encoded", items)
	}
}

func TestAReplyToANameThatCannotBeDecodedCanBeSent(t *testing.T) {
	message := gmailMessage("e1", "=?UTF-8?Q?=80?= <jean@shop.example>", "Facture", "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "e1"})
	formatted, err := formatAddresses(reply.To)
	if err != nil {
		t.Fatalf("reply to = %q cannot be sent: %v", reply.To, err)
	}
	if !slices.Equal(formatted.addresses, []string{"jean@shop.example"}) {
		t.Fatalf("recipients = %v, want the sender alone", formatted.addresses)
	}
}

func TestASubjectIsReadByTheRecipientAsItWasStored(t *testing.T) {
	long := "=?UTF-8?Q?x?= " + strings.Repeat("long ASCII subject ", 12) + "end"
	for subject, want := range map[string]string{
		"Facture":                       "Facture",
		"Facture électricité":           "Facture électricité",
		"Re: =?UTF-8?Q?x?=":             "Re: =?UTF-8?Q?x?=",
		"Re: =?UTF-8?Q?x?= é":           "Re: =?UTF-8?Q?x?= é",
		"Re: =?X-UNKNOWN?Q?a=E9b?= fin": "Re: =?X-UNKNOWN?Q?a=E9b?= fin",
		long:                            long,
	} {
		if got := mimetext.DecodeText(encodedSubject(subject)); got != want {
			t.Errorf("the recipient reads %q, want %q", got, want)
		}
	}
	if got := encodedSubject("Re: =?X-UNKNOWN?Q?a=E9b?="); got != "Re: =?X-UNKNOWN?Q?a=E9b?=" {
		t.Errorf("undecodable subject sent as %q, want it untouched so the recipient can decode it", got)
	}
	if got := encodedSubject("Re: =?UTF-8?Q?x?="); got == "Re: =?UTF-8?Q?x?=" {
		t.Errorf("subject %q sent as is, the recipient would decode it a second time", got)
	}
}

func TestAForgedReplyToKeepsOneRecipient(t *testing.T) {
	message := gmailMessage("e1", encodedDupont, "Facture", "corps", []string{"INBOX"}, syncWhen())
	message.Payload.Headers = append(message.Payload.Headers, header{Name: "Reply-To", Value: `"x@shop.example, y"@bank.example`})
	instance, _, config, _ := encodedMailbox(t, "", message)
	reply := createDraft(t, instance, config, map[string]string{paramReply: "e1"})
	want, err := mail.ParseAddressList(`"x@shop.example, y"@bank.example`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := mail.ParseAddressList(reply.To)
	if err != nil || len(got) != 1 || got[0].Address != want[0].Address {
		t.Fatalf("reply to = %q (%v), want the single forged address %q", reply.To, err, want[0].Address)
	}
}

func TestASplitEncodedWordIsDecodedAcrossTheSpace(t *testing.T) {
	message := gmailMessage("e1", "=?UTF-8?B?YWLD?= =?UTF-8?B?qWNk?= <jean@shop.example>", "=?UTF-8?B?YWLD?= =?UTF-8?Q?=A9cd?=", "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	items := listedSummaries(t, instance, config)
	if len(items) != 1 || items[0].From != "abécd <jean@shop.example>" || items[0].Subject != "abécd" {
		t.Fatalf("listing = %+v, want the split words decoded as one text", items)
	}
}

func TestAnEncodedRunWithAFailedWordIsKeptAsWritten(t *testing.T) {
	subject := "=?UTF-8?B?YWLD?=  =?UTF-8?B?!!!?= fin"
	message := gmailMessage("e1", encodedDupont, subject, "corps", []string{"INBOX"}, syncWhen())
	instance, _, config, _ := encodedMailbox(t, "", message)
	items := listedSummaries(t, instance, config)
	if len(items) != 1 || items[0].Subject != subject {
		t.Fatalf("listing = %+v, want the subject kept byte for byte", items)
	}
}
