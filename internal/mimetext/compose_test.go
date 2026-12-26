package mimetext

import (
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"testing"
	"time"
)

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
	composed, err := Compose(Outgoing{From: "me@example.test", To: strings.Join(recipients, ", "), Subject: subject, Date: time.Now(), MessageID: "<id@example.test>", WithBcc: true})
	if err != nil {
		t.Fatal(err)
	}
	assertHeaderLinesWithinLimit(t, string(composed.Data))
	parsed, err := mail.ReadMessage(strings.NewReader(string(composed.Data)))
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := mail.ParseAddressList(parsed.Header.Get(HeaderTo))
	if err != nil || len(addresses) != len(recipients) {
		t.Fatalf("parsed %d recipients (%v), want %d", len(addresses), err, len(recipients))
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get(HeaderSubject))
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
		if got := DecodeText(encodedSubject(subject)); got != want {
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
