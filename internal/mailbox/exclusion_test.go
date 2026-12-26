package mailbox

import (
	"testing"

	"golang.org/x/net/idna"
)

func TestAnExcludedDomainMatchesItsSubdomainsAndNoOther(t *testing.T) {
	excluded, err := ParseExclusions(" Bank.Example , health.example")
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
		if got := excluded.Excludes(tc.headers...); got != tc.want {
			t.Errorf("%s: excludes(%q) = %v, want %v", tc.name, tc.headers, got, tc.want)
		}
	}
}

func TestADomainOfAnAddressWithoutALocalPartIsWhatFollowsTheAt(t *testing.T) {
	if got := DomainOf("@bank.example"); got != "bank.example" {
		t.Fatalf("domainOf = %q, want bank.example", got)
	}
}

func TestAnEmptyExclusionSettingExcludesNothing(t *testing.T) {
	excluded, err := ParseExclusions("  ")
	if err != nil || excluded.Excludes("x@bank.example") {
		t.Fatalf("empty setting: excludes = %v, err = %v", excluded.Excludes("x@bank.example"), err)
	}
}

func TestAMessageIsExcludedByAnyAddressHeaderAndItsRealAddress(t *testing.T) {
	excluded, err := ParseExclusions("bank.example")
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
		if got := excluded.ExcludesMessage(tc.message.Bounded()); got != tc.want {
			t.Errorf("%s: excludesMessage = %v, want %v", tc.name, got, tc.want)
		}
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
			excluded, err := ParseExclusions(tc.excluded)
			if err != nil {
				t.Fatal(err)
			}
			if got := excluded.Excludes(tc.header); got != tc.want {
				t.Fatalf("excludes(%q) = %v, want %v", tc.header, got, tc.want)
			}
		})
	}
}

func TestAnIdeographicLookalikeDomainIsNotExcluded(t *testing.T) {
	excluded, err := ParseExclusions("société.fr")
	if err != nil {
		t.Fatal(err)
	}
	punycode, err := idna.Lookup.ToASCII("société.fr")
	if err != nil {
		t.Fatal(err)
	}
	if !excluded.Excludes("Banque <x@" + punycode + ">") {
		t.Fatal("the punycode form of the excluded domain is not excluded")
	}
	if excluded.Excludes("x@societe.fr") {
		t.Fatal("a different domain is excluded by a lookalike")
	}
}
