package mailbox

import (
	"maps"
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
	latin  *[latinLimit]string
	others map[rune]string
}

func newFoldTable() *foldTable {
	var latin [latinLimit]string
	for index := range latinLimit {
		latin[index] = foldRuneSlow(rune(index))
	}
	return &foldTable{latin: &latin, others: make(map[rune]string)}
}

func (t *foldTable) fork() *foldTable {
	return &foldTable{latin: t.latin, others: maps.Clone(t.others)}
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
	return t.fold(norm.NFC.String(raw), false).text
}

type foldedText struct {
	text    string
	origins []int
}

func (t *foldTable) fold(composed string, traced bool) foldedText {
	folded := make([]byte, 0, len(composed))
	var origins []int
	inSpace := false
	for start, character := range composed {
		piece := " "
		if unicode.IsSpace(character) {
			if inSpace {
				continue
			}
			inSpace = true
		} else {
			inSpace = false
			piece = t.runeFold(character)
		}
		folded = append(folded, piece...)
		if traced {
			for range len(piece) {
				origins = append(origins, start)
			}
		}
	}
	return foldedText{text: string(folded), origins: origins}
}

func (t *foldTable) excerpt(raw string, terms []string) string {
	composed := norm.NFC.String(raw)
	folded := t.fold(composed, true)
	first := len(folded.text)
	for _, term := range terms {
		if found := strings.Index(folded.text, term); found >= 0 {
			first = min(first, found)
		}
	}
	if first == len(folded.text) {
		return ""
	}
	return excerptAround(composed, folded.origins[first])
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
