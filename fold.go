package mail

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

const (
	latinLimit     = 0x250
	excerptBefore  = 60
	excerptAfter   = 100
	excerptElision = "..."
)

type foldTable struct {
	latin  [latinLimit]string
	others map[rune]string
}

func newFoldTable() *foldTable {
	table := &foldTable{others: make(map[rune]string)}
	for index := range latinLimit {
		table.latin[index] = foldRuneSlow(rune(index))
	}
	return table
}

func newFold() transform.Transformer {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), cases.Fold(), norm.NFC)
}

func foldRuneSlow(character rune) string {
	folded, _, err := transform.String(newFold(), string(character))
	if err != nil {
		return strings.ToLower(string(character))
	}
	return folded
}

func (t *foldTable) runeFold(character rune) string {
	if character < latinLimit {
		return t.latin[character]
	}
	folded, known := t.others[character]
	if !known {
		folded = foldRuneSlow(character)
		t.others[character] = folded
	}
	return folded
}

func (t *foldTable) text(raw string) string {
	folded := make([]byte, 0, len(raw))
	inSpace := false
	for _, character := range raw {
		if unicode.IsSpace(character) {
			if !inSpace {
				folded = append(folded, ' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		folded = append(folded, t.runeFold(character)...)
	}
	return string(folded)
}

func (t *foldTable) prefixAt(text, term string) bool {
	rest := term
	inSpace := false
	for _, character := range text {
		if rest == "" {
			return true
		}
		folded := " "
		if unicode.IsSpace(character) {
			if inSpace {
				continue
			}
			inSpace = true
		} else {
			inSpace = false
			folded = t.runeFold(character)
		}
		if !strings.HasPrefix(rest, folded) {
			return false
		}
		rest = rest[len(folded):]
	}
	return rest == ""
}

func (t *foldTable) firstMatch(text string, terms []string) (int, bool) {
	for start := range text {
		for _, term := range terms {
			if t.prefixAt(text[start:], term) {
				return start, true
			}
		}
	}
	return 0, false
}

func excerptAround(text string, start int) string {
	from := start
	for range excerptBefore {
		if from == 0 {
			break
		}
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	end := start
	for range excerptAfter {
		if end == len(text) {
			break
		}
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	excerpt := strings.Join(strings.Fields(text[from:end]), " ")
	if from > 0 {
		excerpt = excerptElision + excerpt
	}
	if end < len(text) {
		excerpt += excerptElision
	}
	return excerpt
}
