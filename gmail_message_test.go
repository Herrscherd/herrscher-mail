package mail

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func encodedPart(text string) partBody {
	return partBody{Data: base64.RawURLEncoding.EncodeToString([]byte(text))}
}

func TestAMessageKeepsItsThreadingHeadersBccAndAttachmentsWithoutTheirContent(t *testing.T) {
	raw := rawMessage{
		ID: "0a1", LabelIDs: []string{"INBOX", mailbox.StarredLabel},
		Payload: messagePart{
			MimeType: "multipart/mixed",
			Headers: []header{
				{Name: "From", Value: "a@shop.example"},
				{Name: "Bcc", Value: "hidden@bank.example"},
				{Name: "Message-ID", Value: "<m1@shop.example>"},
				{Name: "In-Reply-To", Value: "<m0@shop.example>"},
				{Name: "References", Value: "<m0@shop.example>"},
			},
			Parts: []messagePart{
				{PartID: "0", MimeType: "text/plain", Body: encodedPart("Bonjour")},
				{PartID: "1", MimeType: "application/pdf", Filename: "facture.pdf", Body: partBody{Size: 2048, Data: "ZZZ"}},
			},
		},
	}
	message := newMessage(raw)
	if message.Bcc != "hidden@bank.example" || message.MessageID != "<m1@shop.example>" {
		t.Fatalf("Bcc %q and Message-ID %q, want both kept", message.Bcc, message.MessageID)
	}
	if message.InReplyTo != "<m0@shop.example>" || message.References != "<m0@shop.example>" {
		t.Fatalf("threading headers = %q / %q, want both kept", message.InReplyTo, message.References)
	}
	want := []mailbox.Attachment{{Part: "1", Name: "facture.pdf", Type: "application/pdf", Size: 2048}}
	if len(message.Attachments) != 1 || message.Attachments[0] != want[0] {
		t.Fatalf("attachments = %+v, want %+v", message.Attachments, want)
	}
	if !message.Starred || message.Unread || message.Body != "Bonjour" {
		t.Fatalf("starred=%t unread=%t body=%q, want starred, read, Bonjour", message.Starred, message.Unread, message.Body)
	}
	raw64, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw64), "ZZZ") {
		t.Fatal("the stored message holds the content of an attachment")
	}
}

func TestTheBodyFallsBackToTheTextOfTheHTMLWithoutScriptOrStyle(t *testing.T) {
	markup := `<html><head><title>T</title><style>p{color:red}</style></head>` +
		`<body><script>var x=1</script><p>Bonjour <b>Anne</b></p><div>Merci</div></body></html>`
	raw := rawMessage{Payload: messagePart{MimeType: "multipart/alternative", Parts: []messagePart{
		{MimeType: "text/html", Body: encodedPart(markup)},
	}}}
	if got := newMessage(raw).Body; got != "Bonjour Anne\nMerci" {
		t.Fatalf("body = %q, want the visible text of the HTML", got)
	}
}

func TestAPlainTextBodyIsPreferredOverTheHTML(t *testing.T) {
	raw := rawMessage{Payload: messagePart{MimeType: "multipart/alternative", Parts: []messagePart{
		{MimeType: "text/html", Body: encodedPart("<p>html</p>")},
		{MimeType: "text/plain", Body: encodedPart("plain")},
	}}}
	if got := newMessage(raw).Body; got != "plain" {
		t.Fatalf("body = %q, want the text/plain part", got)
	}
}

func TestABccAddressInAnExcludedDomainExcludesTheMessage(t *testing.T) {
	raw := rawMessage{Payload: messagePart{Headers: []header{{Name: "Bcc", Value: "x@bank.example"}}}}
	if !(mailbox.Exclusions{"bank.example"}).Excludes(raw.addresses()...) {
		t.Fatal("a Bcc address in an excluded domain does not exclude the metadata")
	}
	stored := newMessage(raw)
	if !(mailbox.Exclusions{"bank.example"}).ExcludesMessage(stored) {
		t.Fatal("a stored Bcc address in an excluded domain does not exclude the message")
	}
}
