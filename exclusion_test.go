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

func TestAnEmptyExclusionSettingExcludesNothing(t *testing.T) {
	excluded, err := parseExclusions("  ")
	if err != nil || excluded.excludes("x@bank.example") {
		t.Fatalf("empty setting: excludes = %v, err = %v", excluded.excludes("x@bank.example"), err)
	}
}
