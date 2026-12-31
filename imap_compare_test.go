package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func imapWithAttachment(from, subject, messageID, name, text string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	return "From: " + from + "\r\nTo: reader@example.test\r\nSubject: " + subject +
		"\r\nDate: Fri, 02 Jan 2026 10:00:00 +0000\r\nMessage-ID: <" + messageID + "@example.test>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BND\r\n\r\n" +
		"--BND\r\nContent-Type: text/plain; charset=utf-8\r\n\r\ncorps\r\n" +
		"--BND\r\nContent-Type: text/plain; charset=utf-8; name=\"" + name + "\"\r\n" +
		"Content-Disposition: attachment; filename=\"" + name + "\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + encoded + "\r\n--BND--\r\n"
}

func compareIMAP(t *testing.T, a *account, id, part string) (comparison, error) {
	t.Helper()
	output, err := compare(context.Background(), a, connector.OperationCall{Values: map[string]string{paramID: id, paramPart: part}})
	if err != nil {
		return comparison{}, err
	}
	return decoded[comparison](t, output.Data), nil
}

func imapIdentityOf(t *testing.T, lib *library, subject string) mailbox.Message {
	t.Helper()
	for _, message := range lib.List() {
		if message.Subject == subject {
			return message
		}
	}
	t.Fatalf("no stored message with subject %q", subject)
	return mailbox.Message{}
}

func twoIMAPVersions(t *testing.T) (*fakeIMAP, *fakeIMAPFolder, *account, *library) {
	t.Helper()
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, imapWithAttachment("Ana <ana@shop.example>", "Devis v1", "v1", "devis_v1.txt", "ligne 1\nligne 2\n"))
	fake.add(inbox, imapWithAttachment("Ana <ana@shop.example>", "Devis v2", "v2", "devis_v2.txt", "ligne 1\nligne 2 modifiée\n"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	return fake, inbox, a, lib
}

func TestIMAPCompareReadsTheVersionWithoutMarkingAnything(t *testing.T) {
	fake, _, a, lib := twoIMAPVersions(t)
	current := imapIdentityOf(t, lib, "Devis v2")
	stores := len(fake.commandsContaining("STORE"))
	fetches := len(fake.commandsContaining("UID FETCH"))
	got, err := compareIMAP(t, a, current.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Previous == nil || got.Previous.Name != "devis_v1.txt" {
		t.Fatalf("previous = %+v, want devis_v1.txt", got.Previous)
	}
	if want := "- ligne 2\n+ ligne 2 modifiée"; got.Diff != want {
		t.Fatalf("diff = %q, want %q", got.Diff, want)
	}
	if n := len(fake.commandsContaining("STORE")) - stores; n != 0 {
		t.Fatalf("compare sent %d STORE commands, want none: the message must not be marked read", n)
	}
	if n := len(fake.commandsContaining("UID FETCH")) - fetches; n == 0 {
		t.Fatal("compare fetched no part, want the attachment read by UID FETCH")
	}
	if n := len(fake.commandsContaining("EXAMINE")); n == 0 {
		t.Fatal("compare opened no folder with EXAMINE, want a read-only open")
	}
	if n := len(fake.commandsContaining("SELECT")); n != 0 {
		t.Fatalf("compare sent %d SELECT commands, want none", n)
	}
	for _, command := range fake.commandsContaining("BODY[") {
		if strings.Contains(strings.ReplaceAll(command, "BODY.PEEK[", ""), "BODY[") {
			t.Fatalf("compare sent %q, want PEEK sections only", command)
		}
	}
}

func TestIMAPCompareRefusesAChangedUIDValidity(t *testing.T) {
	fake, inbox, a, lib := twoIMAPVersions(t)
	current := imapIdentityOf(t, lib, "Devis v2")
	fake.setValidity(inbox, 4242)
	if _, err := compareIMAP(t, a, current.ID, ""); !errors.Is(err, ErrIMAPValidity) {
		t.Fatalf("compare after the UIDVALIDITY changed = %v, want ErrIMAPValidity", err)
	}
}

func TestIMAPCompareReportsAMessageGoneFromTheServer(t *testing.T) {
	fake, inbox, a, lib := twoIMAPVersions(t)
	current := imapIdentityOf(t, lib, "Devis v2")
	fake.remove(inbox, inbox.messages[1].uid)
	if _, err := compareIMAP(t, a, current.ID, ""); !errors.Is(err, ErrMessageGone) {
		t.Fatalf("compare of a message gone from the server = %v, want ErrMessageGone", err)
	}
}

func TestIMAPCompareReportsAnAttachmentGoneFromTheServer(t *testing.T) {
	_, inbox, a, lib := twoIMAPVersions(t)
	current := imapIdentityOf(t, lib, "Devis v2")
	inbox.messages[1].raw = "From: Ana <ana@shop.example>\r\nSubject: Devis v2\r\nMessage-ID: <v2@example.test>\r\n\r\ncorps\r\n"
	if _, err := compareIMAP(t, a, current.ID, ""); !errors.Is(err, ErrAttachmentGone) {
		t.Fatalf("compare of an attachment gone from the server = %v, want ErrAttachmentGone", err)
	}
}

func TestIMAPCompareRefusesAnAttachmentAboveTheLimitBeforeConnecting(t *testing.T) {
	fake, _, a, lib := twoIMAPVersions(t)
	current := imapIdentityOf(t, lib, "Devis v2")
	before := fake.connected()
	_, err := a.provider.attachmentContent(context.Background(), lib, current, mailbox.Attachment{Part: "2", Name: "devis_v2.txt", Size: mailbox.MaxAttachmentBytes + 1})
	if !isAttachmentTooLarge(err) {
		t.Fatalf("attachmentContent above the limit = %v, want a too large refusal", err)
	}
	if fake.connected() != before {
		t.Fatalf("connections opened = %d, want none for a refused size", fake.connected()-before)
	}
}

func TestIMAPCompareRefusesAPartLargerThanTheRawBound(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	huge := strings.Repeat("A", rawAttachmentBytes+1)
	fake.add(inbox, imapWithAttachment("Ana <ana@shop.example>", "Gros", "gros", "gros.txt", huge))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	current := imapIdentityOf(t, lib, "Gros")
	_, err := a.provider.attachmentContent(context.Background(), lib, current, mailbox.Attachment{Part: "2", Name: "gros.txt", Size: 10})
	if !isAttachmentTooLarge(err) {
		t.Fatalf("attachmentContent of a part above the raw bound = %v, want a too large refusal", err)
	}
}

func TestCompareErrorsNameNeitherTheFileNorTheToken(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", "tA", when.Add(-time.Hour), textFile("contrat-secret.txt", "un\n"))
	fake.addWithFiles("cb", "ana@shop.example", "tA", when, textFile("contrat-secret_v2.txt", "deux\n"))
	instance, config := comparedMailbox(t, fake)
	delete(fake.attachments, "cb/att-cb-1")
	_, err := runCompare(t, instance, config, "cb", "")
	if err == nil {
		t.Fatal("compare of a gone attachment succeeded, want an error")
	}
	for _, secret := range []string{"contrat-secret", fake.token} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q names %q, want neither the file name nor the token", err.Error(), secret)
		}
	}
}

func TestIMAPCompareRefusesAQuotedPrintablePartWhoseCutRawWouldDecodeSmaller(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	raw := "From: Ana <ana@shop.example>\r\nSubject: Encode\r\nMessage-ID: <encode@example.test>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BND\r\n\r\n" +
		"--BND\r\nContent-Type: text/plain\r\n\r\ncorps\r\n" +
		"--BND\r\nContent-Type: application/octet-stream; name=\"bin.dat\"\r\n" +
		"Content-Disposition: attachment; filename=\"bin.dat\"\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n\r\n" +
		strings.Repeat("=41", 20<<20) + "\r\n--BND--\r\n"
	fake.add(inbox, raw)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	current := imapIdentityOf(t, lib, "Encode")
	_, err := a.provider.attachmentContent(context.Background(), lib, current, mailbox.Attachment{Part: "2", Name: "bin.dat", Size: 10})
	if !isAttachmentTooLarge(err) {
		t.Fatalf("attachmentContent of a cut quoted-printable part = %v, want a too large refusal, not a shortened content", err)
	}
}
