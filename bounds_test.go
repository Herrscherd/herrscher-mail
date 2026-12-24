package mail

import (
	"fmt"
	"slices"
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

func recipientsEndingWith(count int, last string) string {
	var list strings.Builder
	for index := range count {
		fmt.Fprintf(&list, "p%d@d%d.example, ", index, index)
	}
	return list.String() + last
}

func TestAnExclusionAddedLaterMatchesARecipientBeyondTheStoredHeader(t *testing.T) {
	for _, name := range []string{"To", "Cc"} {
		stored := newMessage(rawMessage{Payload: messagePart{Headers: []header{
			{Name: "From", Value: "shop@shop.example"},
			{Name: name, Value: recipientsEndingWith(100, "x@bank.example")},
		}}})
		if strings.Contains(stored.To+stored.Cc, "bank.example") {
			t.Fatalf("%s: the header is not cut, the test proves nothing", name)
		}
		if !(exclusions{"bank.example"}).excludesMessage(stored) {
			t.Errorf("%s: a recipient beyond the cut does not exclude the stored message", name)
		}
		if (exclusions{"other.example"}).excludesMessage(stored) {
			t.Errorf("%s: a message with a complete record is excluded by an unrelated domain", name)
		}
	}
}

func TestAMessageWhoseDomainsAreNotAllRecordedIsExcludedByAnyExclusion(t *testing.T) {
	cases := map[string]string{
		"too many domains":  recipientsEndingWith(maxDomains, "x@zz.example"),
		"a domain too long": "x@" + strings.Repeat("a.", maxDomainBytes) + "example",
	}
	for name, recipients := range cases {
		stored := newMessage(rawMessage{Payload: messagePart{Headers: []header{{Name: "To", Value: recipients}}}})
		if len(stored.Domains) > maxDomains {
			t.Errorf("%s: %d domains stored, want at most %d", name, len(stored.Domains), maxDomains)
		}
		if !(exclusions{"bank.example"}).excludesMessage(stored) {
			t.Errorf("%s: an incomplete record is not excluded", name)
		}
		if (exclusions{}).excludesMessage(stored) {
			t.Errorf("%s: a message is excluded although no domain is", name)
		}
	}
}

func TestCutReferencesKeepTheFirstAndTheLastWholeIdentifiers(t *testing.T) {
	var identifiers []string
	for index := range 100 {
		identifiers = append(identifiers, fmt.Sprintf("<message-%03d@shop.example>", index))
	}
	message := newMessage(rawMessage{Payload: messagePart{Headers: []header{{Name: "References", Value: strings.Join(identifiers, " ")}}}})
	kept := strings.Fields(message.References)
	if len(message.References) > maxFieldBytes || len(kept) < 3 {
		t.Fatalf("references = %d bytes and %d identifiers, want several within %d bytes", len(message.References), len(kept), maxFieldBytes)
	}
	if kept[0] != identifiers[0] {
		t.Errorf("first reference = %q, want the root of the thread %q", kept[0], identifiers[0])
	}
	tail := identifiers[len(identifiers)-len(kept)+1:]
	if !slices.Equal(kept[1:], tail) {
		t.Errorf("last references = %q, want the most recent ones, whole and in order: %q", kept[1:], tail)
	}
	if !message.Truncated {
		t.Error("a message with cut references is not marked truncated")
	}
}
