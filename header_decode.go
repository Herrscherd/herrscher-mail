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
	words := encodedWordOnly.FindAllString(run, -1)
	parts := make([]string, 0, len(words))
	for _, word := range words {
		text, err := new(mime.WordDecoder).Decode(word)
		if err != nil {
			return run
		}
		parts = append(parts, text)
	}
	text := strings.Join(parts, "")
	if !utf8.ValidString(text) || hasControl(text) {
		return run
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
	spec := (&mail.Address{Address: address.Address}).String()
	switch name := address.Name; {
	case name == "" || hasControl(name):
		return spec[1 : len(spec)-1]
	case strings.ContainsAny(name, nameSpecials):
		return quotedName(name) + " " + spec
	default:
		return name + " " + spec
	}
}

func quotedName(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

func hasControl(text string) bool {
	return strings.IndexFunc(text, unicode.IsControl) >= 0
}
