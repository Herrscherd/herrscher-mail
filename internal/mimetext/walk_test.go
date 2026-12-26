package mimetext

import (
	"fmt"
	"testing"
)

func mimeMessage(headers, body string) []byte {
	return []byte("From: alice@example.test\r\nSubject: Mime\r\nMessage-ID: <mime@example.test>\r\n" + headers + "\r\n" + body)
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
	if walkTruncated(nestedMIMEMessage(mimeMaxDepth - 2)) {
		t.Fatal("a MIME tree within the bound is marked truncated")
	}
	if !walkTruncated(nestedMIMEMessage(mimeMaxDepth + 2)) {
		t.Fatal("a MIME tree deeper than the bound is not marked truncated")
	}
}

func walkTruncated(raw []byte) bool {
	header, body, err := ReadEntity(raw)
	if err != nil {
		return true
	}
	content, walkErr := Walk(header, body, Limits{Parts: 100, Attachments: 100})
	return content.Truncated || walkErr != nil
}
