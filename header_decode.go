package mail

import (
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const nameSpecials = `()<>[]:;@\,."`

var (
	encodedWordRun  = regexp.MustCompile(`=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=(?:\s+=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=)*`)
	encodedWordOnly = regexp.MustCompile(`=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=`)
)

func decodeText(text string) string {
	if !strings.Contains(text, "=?") {
		return text
	}
	return encodedWordRun.ReplaceAllStringFunc(text, decodeRun)
}

func decodeRun(run string) string {
	var decoded strings.Builder
	for _, word := range encodedWordOnly.FindAllString(run, -1) {
		decoded.WriteString(decodeWord(word))
	}
	return decoded.String()
}

func decodeWord(word string) string {
	text, err := new(mime.WordDecoder).Decode(word)
	if err != nil || !utf8.ValidString(text) || hasControl(text) {
		return word
	}
	return text
}

func displayAddresses(header string) string {
	list, err := mail.ParseAddressList(header)
	if err != nil {
		return header
	}
	shown := make([]string, 0, len(list))
	for _, address := range list {
		shown = append(shown, displayAddress(address))
	}
	return strings.Join(shown, ", ")
}

func displayAddress(address *mail.Address) string {
	switch name := address.Name; {
	case name == "" || hasControl(name):
		return address.Address
	case strings.ContainsAny(name, nameSpecials):
		return quotedName(name) + " <" + address.Address + ">"
	default:
		return name + " <" + address.Address + ">"
	}
}

func quotedName(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

func hasControl(text string) bool {
	return strings.IndexFunc(text, unicode.IsControl) >= 0
}
