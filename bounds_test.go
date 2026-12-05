package mail

import (
	"strings"
	"testing"
)

func TestAHugeSubjectAndHeadersAreBoundedBeforeStorage(t *testing.T) {
	huge := strings.Repeat("s", 2<<20)
	raw := rawMessage{
		ID:      "a1",
		Snippet: huge,
		Payload: messagePart{Headers: []header{
			{Name: "Subject", Value: huge},
			{Name: "From", Value: strings.Repeat("f", 2<<20) + "@shop.example"},
		}},
	}
	message := newMessage(raw)
	if len(message.Subject) > maxFieldBytes || len(message.From) > maxFieldBytes {
		t.Fatalf("subject %d and from %d bytes, want at most %d", len(message.Subject), len(message.From), maxFieldBytes)
	}
	if len(message.Snippet) > maxSnippetBytes {
		t.Fatalf("snippet %d bytes, want at most %d", len(message.Snippet), maxSnippetBytes)
	}
	if !message.Truncated {
		t.Fatal("a cut message is not marked truncated")
	}
}

func TestAHeaderInsideItsBoundIsKeptWhole(t *testing.T) {
	message := newMessage(rawMessage{Payload: messagePart{Headers: []header{{Name: "Subject", Value: "Colis prêt"}}}})
	if message.Subject != "Colis prêt" || message.Truncated {
		t.Fatalf("subject = %q truncated = %v", message.Subject, message.Truncated)
	}
}
