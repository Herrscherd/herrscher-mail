package mail

import (
	"errors"
	"testing"
)

func TestAnExcludedDomainThatIsNotADomainIsRefused(t *testing.T) {
	for _, raw := range []string{"bank", "@bank.example", "bank.example/x", "bank..example", "a b.example"} {
		if _, err := parseExclusions(raw); !errors.Is(err, ErrBadExclusion) {
			t.Errorf("parseExclusions(%q) = %v, want ErrBadExclusion", raw, err)
		}
	}
}

func TestEverySenderHeaderOccurrenceIsRead(t *testing.T) {
	excluded, err := parseExclusions("bank.example")
	if err != nil {
		t.Fatal(err)
	}
	raw := rawMessage{Payload: messagePart{Headers: []header{
		{Name: "From", Value: "shop@shop.example"},
		{Name: "from", Value: "x@bank.example"},
	}}}
	if !excluded.ExcludesMessage(newMessage(raw)) {
		t.Fatal("a second From header to an excluded domain was not read")
	}
}
