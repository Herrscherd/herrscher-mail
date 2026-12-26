package mailbox

import (
	"fmt"
	"strings"
	"testing"
)

func TestAFieldBeyondItsBoundIsCutAndMarkedTruncated(t *testing.T) {
	message := Message{Subject: strings.Repeat("s", MaxFieldBytes+1)}.Bounded()
	if len(message.Subject) != MaxFieldBytes || !message.Truncated {
		t.Fatalf("subject = %d bytes, truncated = %v, want %d bytes marked truncated", len(message.Subject), message.Truncated, MaxFieldBytes)
	}
	message = Message{Snippet: strings.Repeat("s", maxSnippetBytes+1)}.Bounded()
	if len(message.Snippet) != maxSnippetBytes || !message.Truncated {
		t.Fatalf("snippet = %d bytes, truncated = %v, want %d bytes marked truncated", len(message.Snippet), message.Truncated, maxSnippetBytes)
	}
}

func TestAMessageWhoseDomainsAreNotAllRecordedIsExcludedByAnyExclusion(t *testing.T) {
	excluded, err := ParseExclusions("bank.example")
	if err != nil {
		t.Fatal(err)
	}
	var many strings.Builder
	for index := range maxDomains {
		fmt.Fprintf(&many, "p%d@d%d.example, ", index, index)
	}
	cases := map[string]Message{
		"too many domains":  Message{To: many.String() + "x@zz.example"}.Bounded(),
		"a domain too long": Message{To: "x@" + strings.Repeat("a.", maxDomainBytes) + "example"}.Bounded(),
		"a cut list alone":  {DomainsCut: true},
	}
	for name := range cases {
		stored := cases[name]
		if len(stored.Domains) > maxDomains {
			t.Errorf("%s: %d domains stored, want at most %d", name, len(stored.Domains), maxDomains)
		}
		if !excluded.ExcludesMessage(stored) {
			t.Errorf("%s: an incomplete record is not excluded", name)
		}
		if (Exclusions{}).ExcludesMessage(stored) {
			t.Errorf("%s: a message is excluded although no domain is", name)
		}
	}
}
