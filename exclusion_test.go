package mail

import (
	"errors"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func mustExclude(t *testing.T, domains string) mailbox.Exclusions {
	t.Helper()
	excluded, err := parseExclusions(domains)
	if err != nil {
		t.Fatal(err)
	}
	return excluded
}

func TestAnExcludedDomainThatIsNotADomainIsRefused(t *testing.T) {
	for _, raw := range []string{"bank", "@bank.example", "bank.example/x", "bank..example", "a b.example"} {
		_, err := parseExclusions(raw)
		if !errors.Is(err, ErrBadExclusion) || !strings.Contains(err.Error(), `"`+raw+`"`) {
			t.Errorf("parseExclusions(%q) = %v, want ErrBadExclusion naming the domain", raw, err)
		}
	}
}

func TestEverySenderHeaderOccurrenceIsRead(t *testing.T) {
	excluded := mustExclude(t, "bank.example")
	raw := rawMessage{Payload: messagePart{Headers: []header{
		{Name: "From", Value: "shop@shop.example"},
		{Name: "from", Value: "x@bank.example"},
	}}}
	if !excluded.ExcludesMessage(newMessage(raw)) {
		t.Fatal("a second From header to an excluded domain was not read")
	}
}
