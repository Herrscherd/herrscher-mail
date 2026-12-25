package mail

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func mimeInternalDate() time.Time {
	return time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
}

func mimeMessage(headers, body string) []byte {
	return []byte("From: alice@example.test\r\nSubject: Mime\r\nMessage-ID: <mime@example.test>\r\n" + headers + "\r\n" + body)
}

func TestIMAPMessageKeepsABodyWithAByteOutsideItsCharset(t *testing.T) {
	raw := mimeMessage("Content-Type: text/plain; charset=shift_jis\r\n", "avant \xff apres\r\n")
	message := buildIMAPMessage("i10", raw, false, nil, mimeInternalDate())
	if message.Subject != "Mime" || !strings.Contains(message.Body, "avant") || !strings.Contains(message.Body, "apres") {
		t.Fatalf("message = subject %q body %q, want the message kept with its text", message.Subject, message.Body)
	}
	unknown := mimeMessage("Content-Type: text/plain; charset=x-unknown-label\r\n", "hello\r\n")
	if got := buildIMAPMessage("i11", unknown, false, nil, mimeInternalDate()).Body; !strings.Contains(got, "hello") {
		t.Fatalf("unknown charset body = %q, want the bytes kept", got)
	}
}

func TestIMAPMessageDecodesBase64AndQuotedPrintable(t *testing.T) {
	base64Message := mimeMessage("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n", "SGVsbG8gd29ybGQ=\r\n")
	if got := buildIMAPMessage("i1", base64Message, false, nil, mimeInternalDate()).Body; !strings.Contains(got, "Hello world") {
		t.Fatalf("base64 body = %q, want Hello world", got)
	}
	quoted := mimeMessage("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n", "caf=C3=A9 =\r\nsuite\r\n")
	if got := buildIMAPMessage("i2", quoted, false, nil, mimeInternalDate()).Body; !strings.Contains(got, "café suite") {
		t.Fatalf("quoted-printable body = %q, want café suite", got)
	}
}

func TestIMAPMessageDecodesALegacyCharset(t *testing.T) {
	raw := mimeMessage("Content-Type: text/plain; charset=iso-8859-1\r\n", "caf\xe9\r\n")
	if got := buildIMAPMessage("i3", raw, false, nil, mimeInternalDate()).Body; !strings.Contains(got, "café") {
		t.Fatalf("iso-8859-1 body = %q, want café", got)
	}
}

func TestIMAPMessageNamesAttachmentsFromRFC2231(t *testing.T) {
	raw := mimeMessage(`Content-Type: multipart/mixed; boundary="b"`+"\r\n", "--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename*=utf-8''%C3%A9t%C3%A9.txt\r\n\r\ndata\r\n--b--\r\n")
	message := buildIMAPMessage("i4", raw, false, nil, mimeInternalDate())
	if len(message.Attachments) != 1 || message.Attachments[0].Name != "été.txt" {
		t.Fatalf("attachments = %+v, want one named été.txt", message.Attachments)
	}
}

func TestIMAPBrokenMIMEIsKeptAndMarkedTruncated(t *testing.T) {
	raw := mimeMessage("Content-Type: multipart/mixed\r\n", "--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n")
	message := buildIMAPMessage("i5", raw, false, nil, mimeInternalDate())
	if message.Subject != "Mime" || !message.Truncated {
		t.Fatalf("broken MIME message = subject %q truncated %v, want kept and marked", message.Subject, message.Truncated)
	}
}

func nestedMIMEPart(depth int) string {
	if depth == 0 {
		return "Content-Type: text/plain\r\n\r\ninner\r\n"
	}
	return fmt.Sprintf("Content-Type: multipart/mixed; boundary=\"n%d\"\r\n\r\n--n%d\r\n%s\r\n--n%d--\r\n", depth, depth, nestedMIMEPart(depth-1), depth)
}

func nestedMIMEMessage(depth int) []byte {
	body := "--root\r\n" + nestedMIMEPart(depth) + "\r\n--root--\r\n"
	return mimeMessage("Content-Type: multipart/mixed; boundary=\"root\"\r\n", body)
}

func TestIMAPMIMEDepthIsBounded(t *testing.T) {
	if buildIMAPMessage("i6", nestedMIMEMessage(mimeMaxDepth-2), false, nil, mimeInternalDate()).Truncated {
		t.Fatal("a MIME tree within the bound is marked truncated")
	}
	if !buildIMAPMessage("i6", nestedMIMEMessage(mimeMaxDepth+2), false, nil, mimeInternalDate()).Truncated {
		t.Fatal("a MIME tree deeper than the bound is not marked truncated")
	}
}

func TestIMAPMIMEPartsAreBounded(t *testing.T) {
	var body strings.Builder
	for index := range mimeMaxParts + 10 {
		fmt.Fprintf(&body, "--p\r\nContent-Type: text/plain\r\n\r\npart %d\r\n", index)
	}
	_, _ = body.WriteString("--p--\r\n")
	raw := mimeMessage(`Content-Type: multipart/mixed; boundary="p"`+"\r\n", body.String())
	if !buildIMAPMessage("i7", raw, false, nil, mimeInternalDate()).Truncated {
		t.Fatal("more parts than the bound are not marked truncated")
	}
}

func TestIMAPThreadFollowsReferences(t *testing.T) {
	root := mimeMessage("Content-Type: text/plain\r\n", "first\r\n")
	reply := []byte("From: bob@example.test\r\nSubject: Re: Mime\r\nMessage-ID: <reply@example.test>\r\nIn-Reply-To: <mime@example.test>\r\nReferences: <mime@example.test>\r\nContent-Type: text/plain\r\n\r\nsecond\r\n")
	first := buildIMAPMessage("i8", root, false, nil, mimeInternalDate())
	second := buildIMAPMessage("i9", reply, false, nil, mimeInternalDate())
	if first.Thread == "" || first.Thread != second.Thread {
		t.Fatalf("threads = %q and %q, want the same thread", first.Thread, second.Thread)
	}
}

func TestIMAPIdentityFollowsFolderValidityAndUID(t *testing.T) {
	base := imapIdentity("INBOX", 1, 5)
	if base != imapIdentity("INBOX", 1, 5) {
		t.Fatal("the identity of the same copy changes between passes")
	}
	for _, other := range []string{imapIdentity("Archive", 1, 5), imapIdentity("INBOX", 2, 5), imapIdentity("INBOX", 1, 6)} {
		if other == base {
			t.Fatalf("identity %s collides with %s", other, base)
		}
	}
}

func TestIMAPMailboxNamesDecodeFromModifiedUTF7(t *testing.T) {
	cases := map[string]string{
		"Projets &AOk-": "Projets é",
		"&ZeVnLIqe-":    "日本語",
		"a&-b":          "a&b",
		"INBOX":         "INBOX",
	}
	for raw, want := range cases {
		if got := decodeMailboxName(raw); got != want {
			t.Fatalf("decodeMailboxName(%q) = %q, want %q", raw, got, want)
		}
	}
}
