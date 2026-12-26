package imap

import "testing"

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
