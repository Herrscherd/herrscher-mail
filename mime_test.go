package mail

import (
	"fmt"
	"mime"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheEnvelopeHoldsEachRecipientOnceAndNeverTheSender(t *testing.T) {
	draft := Draft{From: "me@example.test", To: "alice@partner.test", Cc: "alice@partner.test, bob@partner.test", Bcc: "carol@partner.test"}
	message, err := buildOutgoing(draft, nil, "<id@example.test>", time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alice@partner.test", "bob@partner.test", "carol@partner.test"}
	if !slices.Equal(message.Envelope, want) {
		t.Fatalf("envelope = %v, want %v", message.Envelope, want)
	}
}

func TestLongHeadersAreFoldedAndParseBack(t *testing.T) {
	var recipients []string
	for index := range 200 {
		recipients = append(recipients, fmt.Sprintf("destinataire-%03d@partner.test", index))
	}
	longASCII := strings.TrimSpace(strings.Repeat("Relance du dossier annuel ", 60))
	longAccented := strings.TrimSpace(strings.Repeat("Réunion de préparation très importante ", 40))
	for _, subject := range []string{longASCII, longAccented} {
		assertFoldedAndParsesBack(t, recipients, subject)
	}
}

func assertFoldedAndParsesBack(t *testing.T, recipients []string, subject string) {
	t.Helper()
	draft := Draft{From: "me@example.test", To: strings.Join(recipients, ", "), Subject: subject}
	message, err := buildOutgoing(draft, nil, "<id@example.test>", time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	assertHeaderLinesWithinLimit(t, string(message.Data))
	parsed, err := mail.ReadMessage(strings.NewReader(string(message.Data)))
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := mail.ParseAddressList(parsed.Header.Get(headerTo))
	if err != nil || len(addresses) != len(recipients) {
		t.Fatalf("parsed %d recipients (%v), want %d", len(addresses), err, len(recipients))
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get(headerSubject))
	if err != nil || decoded != subject {
		t.Fatalf("subject parsed back = %q (%v), want the original", decoded, err)
	}
}

func assertHeaderLinesWithinLimit(t *testing.T, data string) {
	t.Helper()
	header, _, found := strings.Cut(data, "\r\n\r\n")
	if !found {
		t.Fatal("no header end in the built message")
	}
	for _, line := range strings.Split(header, "\r\n") {
		if len(line) > maxHeaderLine {
			t.Fatalf("a header line is %d bytes, want at most %d", len(line), maxHeaderLine)
		}
	}
}
