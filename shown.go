package mail

import (
	"strings"
	"unicode"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

func shownText(render connector.TextRenderer) connector.TextRenderer {
	return func(view connector.TextView) (string, error) {
		text, err := render(view)
		return harmless(text), err
	}
}

func harmless(text string) string {
	return strings.Map(func(character rune) rune {
		if character == '\n' || character == '\t' {
			return character
		}
		if unicode.IsControl(character) || unicode.Is(unicode.Bidi_Control, character) {
			return unicode.ReplacementChar
		}
		return character
	}, strings.ReplaceAll(text, "\r\n", "\n"))
}
