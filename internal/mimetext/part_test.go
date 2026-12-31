package mimetext

import (
	"errors"
	"testing"
)

func TestDecodePartDecodesTheTransferEncoding(t *testing.T) {
	cases := []struct {
		name     string
		header   string
		body     string
		wantType string
		wantData string
	}{
		{
			name:     "base64 with line breaks",
			header:   "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			body:     "aGVsbG8g\r\nd29ybGQ=\r\n",
			wantType: "text/plain",
			wantData: "hello world",
		},
		{
			name:     "quoted printable",
			header:   "Content-Type: text/plain\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
			body:     "caf=C3=A9",
			wantType: "text/plain",
			wantData: "café",
		},
		{
			name:     "identity",
			header:   "Content-Type: application/pdf\r\n\r\n",
			body:     "%PDF-1.4",
			wantType: "application/pdf",
			wantData: "%PDF-1.4",
		},
	}
	for _, tc := range cases {
		part, err := DecodePart([]byte(tc.header), []byte(tc.body), 1<<10)
		if err != nil {
			t.Fatalf("%s: DecodePart() error %v", tc.name, err)
		}
		if part.Type != tc.wantType || string(part.Data) != tc.wantData {
			t.Errorf("%s: DecodePart() = type %q data %q, want type %q data %q", tc.name, part.Type, part.Data, tc.wantType, tc.wantData)
		}
	}
}

func TestDecodePartKeepsTheCharsetOfTheHeader(t *testing.T) {
	part, err := DecodePart([]byte("Content-Type: text/csv; charset=ISO-8859-1\r\n\r\n"), []byte("a;b"), 16)
	if err != nil {
		t.Fatal(err)
	}
	if part.Charset != "ISO-8859-1" {
		t.Fatalf("DecodePart() charset = %q, want ISO-8859-1", part.Charset)
	}
}

func TestDecodePartRefusesAPartAboveTheLimit(t *testing.T) {
	_, err := DecodePart([]byte("Content-Type: text/plain\r\n\r\n"), []byte("0123456789"), 9)
	if !errors.Is(err, ErrPartTooLarge) {
		t.Fatalf("DecodePart() above the limit = %v, want ErrPartTooLarge", err)
	}
	part, err := DecodePart([]byte("Content-Type: text/plain\r\n\r\n"), []byte("012345678"), 9)
	if err != nil || len(part.Data) != 9 {
		t.Fatalf("DecodePart() at the limit = %d bytes, %v, want 9 bytes", len(part.Data), err)
	}
}

func TestDecodePartRefusesABrokenBase64Body(t *testing.T) {
	_, err := DecodePart([]byte("Content-Transfer-Encoding: base64\r\n\r\n"), []byte("!!!!"), 16)
	if !errors.Is(err, ErrPartUnreadable) {
		t.Fatalf("DecodePart() on broken base64 = %v, want ErrPartUnreadable", err)
	}
}

func TestDecodeCharsetReadsTheLabelledCharset(t *testing.T) {
	if got := DecodeCharset("iso-8859-1", []byte{0x63, 0x61, 0x66, 0xe9}); got != "café" {
		t.Fatalf("DecodeCharset(iso-8859-1) = %q, want café", got)
	}
	if got := DecodeCharset("utf-8", []byte("café")); got != "café" {
		t.Fatalf("DecodeCharset(utf-8) = %q, want café", got)
	}
}
