package mimetext

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const (
	nameSpecials    = `()<>[]:;@\,."`
	encodedWordOpen = "=?"
	heldWordOpen    = "\ufdd0"
)

var (
	errCharset  = errors.New("charset cannot be decoded")
	errHeldWord = errors.New("header holds a reserved character")

	encodedWordRun  = regexp.MustCompile(`=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=(?:\s+=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=)*`)
	encodedWordOnly = regexp.MustCompile(`=\?[^?\s]+\?[QqBb]\?[^?\s]*\?=`)
)

func withStrictCharset(word string) string {
	label, rest, _ := strings.Cut(strings.TrimPrefix(word, encodedWordOpen), "?")
	label, _, _ = strings.Cut(label, "*")
	switch strings.ToLower(label) {
	case "us-ascii":
		label = "ascii"
	case "iso-8859-1":
		label = "latin1"
	}
	return encodedWordOpen + label + "?" + rest
}

func strictCharsetReader(label string, input io.Reader) (io.Reader, error) {
	reader, err := charset.NewReaderLabel(label, input)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCharset, err)
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCharset, err)
	}
	if bytes.ContainsRune(decoded, utf8.RuneError) {
		return nil, errCharset
	}
	return bytes.NewReader(decoded), nil
}

// DecodeText returns text with its RFC 2047 encoded words decoded, and text unchanged when a word cannot be read.
func DecodeText(text string) string {
	if !strings.Contains(text, encodedWordOpen) {
		return text
	}
	return encodedWordRun.ReplaceAllStringFunc(text, decodeRun)
}

func decodeRun(run string) string {
	decoder := mime.WordDecoder{CharsetReader: strictCharsetReader}
	words := encodedWordOnly.FindAllString(run, -1)
	parts := make([]string, 0, len(words))
	for _, word := range words {
		text, err := decoder.Decode(withStrictCharset(word))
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

// DisplayAddresses returns an address list as the operator reads it: decoded display names, bare addresses kept exact.
func DisplayAddresses(header string) string {
	list, err := addressesWithEncodedNames(header)
	if err != nil {
		return header
	}
	shown := make([]string, 0, len(list))
	for _, address := range list {
		shown = append(shown, displayAddress(address))
	}
	return strings.Join(shown, ", ")
}

func addressesWithEncodedNames(header string) ([]*mail.Address, error) {
	if strings.Contains(header, heldWordOpen) {
		return nil, errHeldWord
	}
	list, err := mail.ParseAddressList(strings.ReplaceAll(header, encodedWordOpen, heldWordOpen))
	if err != nil {
		return nil, fmt.Errorf("address list: %w", err)
	}
	for _, address := range list {
		address.Name = strings.ReplaceAll(address.Name, heldWordOpen, encodedWordOpen)
		address.Address = strings.ReplaceAll(address.Address, heldWordOpen, encodedWordOpen)
	}
	return list, nil
}

func displayAddress(address *mail.Address) string {
	spec := (&mail.Address{Address: address.Address}).String()
	switch name := DecodeText(strings.ReplaceAll(address.Name, "\t", " ")); {
	case name == "" || hasControl(name):
		return spec[1 : len(spec)-1]
	case needsQuotes(name):
		return quotedName(name) + " " + spec
	default:
		return name + " " + spec
	}
}

func needsQuotes(name string) bool {
	return strings.ContainsAny(name, nameSpecials) ||
		strings.Contains(name, encodedWordOpen) ||
		name != strings.Join(strings.Fields(name), " ")
}

func quotedName(name string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
}

func hasControl(text string) bool {
	return strings.IndexFunc(text, unicode.IsControl) >= 0
}
