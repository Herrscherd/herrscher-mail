package mailbox

import (
	"strings"
	"testing"
)

func TestFoldMatchesTheFormsOfOneText(t *testing.T) {
	folds := newFoldTable()
	cases := []struct{ name, left, right string }{
		{"decomposed accent", "e\u0301te\u0301", "ÉTÉ"},
		{"sharp s", "Straße", "STRASSE"},
		{"dotted capital i", "İstanbul", "istanbul"},
		{"ligature", "ﬁche", "FICHE"},
		{"final sigma", "ΟΔΟΣ", "οδος"},
		{"cyrillic", "СЧЁТ", "счет"},
		{"decomposed hangul", "\u1112\u1161\u11ab", "한"},
		{"runs of spaces", "a \t\u00a0\nb", "A b"},
	}
	for _, item := range cases {
		if left, right := folds.text(item.left), folds.text(item.right); left != right || left == "" {
			t.Errorf("%s: %q folds to %q and %q to %q, want the same text", item.name, item.left, left, item.right, right)
		}
	}
}

func TestExcerptStartsAtTheFirstMatchOfTheOriginalText(t *testing.T) {
	folds := newFoldTable()
	before := strings.Repeat("ß", excerptBefore+5)
	got := folds.excerpt(before+"  Échéance\n demain "+strings.Repeat("é", excerptAfter), []string{"zzz", "demain", "echeance dem", "demain"})
	want := excerptElision + strings.Repeat("ß", excerptBefore-2) + " Échéance demain " + strings.Repeat("é", excerptAfter-len([]rune("Échéance\n demain "))) + excerptElision
	if got != want {
		t.Fatalf("excerpt = %q, want %q", got, want)
	}
	if got = folds.excerpt("Bonjour", []string{"absent"}); got != "" {
		t.Fatalf("excerpt = %q, want none without a match", got)
	}
}

func BenchmarkFoldOfANonLatinBody(b *testing.B) {
	body := strings.Repeat("Счёт за март готов ", 5000)
	for range b.N {
		newFoldTable().text(body)
	}
}
