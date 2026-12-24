package mail

import (
	"errors"
	"testing"
)

func TestAnExcludedDomainMatchesItsSubdomainsAndNoOther(t *testing.T) {
	excluded, err := parseExclusions(" Bank.Example , health.example")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		headers []string
		want    bool
	}{
		{"exact domain in any case", []string{"Ceo <CEO@BANK.example>"}, true},
		{"subdomain", []string{"x@mail.bank.example"}, true},
		{"second recipient", []string{"a@shop.example", "b@bank.example"}, true},
		{"lookalike suffix", []string{"x@notbank.example"}, false},
		{"unrelated", []string{"alice@shop.example"}, false},
		{"empty headers", []string{"", ""}, false},
		{"unparseable list still reads every address", []string{"a@shop.example, b@bank.example, ("}, true},
	}
	for _, tc := range cases {
		if got := excluded.excludes(tc.headers...); got != tc.want {
			t.Errorf("%s: excludes(%q) = %v, want %v", tc.name, tc.headers, got, tc.want)
		}
	}
}

func TestAnExcludedDomainThatIsNotADomainIsRefused(t *testing.T) {
	for _, raw := range []string{"bank", "@bank.example", "bank.example/x", "bank..example", "a b.example"} {
		if _, err := parseExclusions(raw); !errors.Is(err, ErrBadExclusion) {
			t.Errorf("parseExclusions(%q) = %v, want ErrBadExclusion", raw, err)
		}
	}
}

func TestADomainOfAnAddressWithoutALocalPartIsWhatFollowsTheAt(t *testing.T) {
	if got := domainOf("@bank.example"); got != "bank.example" {
		t.Fatalf("domainOf = %q, want bank.example", got)
	}
}

func TestAnEmptyExclusionSettingExcludesNothing(t *testing.T) {
	excluded, err := parseExclusions("  ")
	if err != nil || excluded.excludes("x@bank.example") {
		t.Fatalf("empty setting: excludes = %v, err = %v", excluded.excludes("x@bank.example"), err)
	}
}

func TestAMessageIsExcludedByAnyAddressHeaderAndItsRealAddress(t *testing.T) {
	excluded, err := parseExclusions("bank.example")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		message Message
		want    bool
	}{
		{"reply-to to an excluded domain", Message{From: "shop@shop.example", ReplyTo: "x@bank.example"}, true},
		{"sender to an excluded domain", Message{From: "shop@shop.example", Sender: "x@bank.example"}, true},
		{"excluded domain only in a display name", Message{From: "bank.example <shop@shop.example>"}, false},
		{"excluded real address behind a display name", Message{From: "Bank Team <team@bank.example>"}, true},
	}
	for _, tc := range cases {
		if got := excluded.excludesMessage(tc.message.bounded()); got != tc.want {
			t.Errorf("%s: excludesMessage = %v, want %v", tc.name, got, tc.want)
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
	if !excluded.excludesMessage(newMessage(raw)) {
		t.Fatal("a second From header to an excluded domain was not read")
	}
}

func TestAnExcludedDomainMatchesAcrossUnicodeAndPunycodeSpellings(t *testing.T) {
	cases := []struct {
		name     string
		excluded string
		header   string
		want     bool
	}{
		{"unicode exclusion, punycode sender", "société.fr", "Banque <x@XN--SOCIT-ESAB.fr>", true},
		{"unicode exclusion, punycode subdomain in mixed case", "SOCIÉTÉ.fr", "x@Mail.xn--socit-esab.FR", true},
		{"punycode exclusion, unicode sender", "XN--Socit-Esab.fr", "Banque <x@Société.fr>", true},
		{"punycode exclusion, unicode subdomain", "xn--socit-esab.fr", "x@Mail.Société.FR", true},
		{"unicode exclusion, ascii lookalike", "société.fr", "x@socit-esab.fr", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			excluded, err := parseExclusions(tc.excluded)
			if err != nil {
				t.Fatal(err)
			}
			if got := excluded.excludes(tc.header); got != tc.want {
				t.Fatalf("excludes(%q) = %v, want %v", tc.header, got, tc.want)
			}
		})
	}
}
