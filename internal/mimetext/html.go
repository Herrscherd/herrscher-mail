package mimetext

import (
	"strings"

	"golang.org/x/net/html"
)

// HTMLText returns the readable text of an HTML document, its scripts and styles left out.
func HTMLText(markup string) string {
	if markup == "" {
		return ""
	}
	tokens := html.NewTokenizer(strings.NewReader(markup))
	var parts []string
	skipping := 0
	for {
		switch tokens.Next() {
		case html.CommentToken, html.DoctypeToken:
		case html.ErrorToken:
			return normalizeLines(strings.Join(parts, ""))
		case html.TextToken:
			if skipping == 0 {
				parts = append(parts, tokens.Token().Data)
			}
		case html.StartTagToken:
			name := tokens.Token().Data
			if skippedElement(name) {
				skipping++
			}
			parts = appendBlock(parts, name)
		case html.SelfClosingTagToken:
			parts = appendBlock(parts, tokens.Token().Data)
		case html.EndTagToken:
			name := tokens.Token().Data
			if skippedElement(name) && skipping > 0 {
				skipping--
			}
			parts = appendBlock(parts, name)
		}
	}
}

func appendBlock(parts []string, name string) []string {
	if blockElement(name) {
		return append(parts, "\n")
	}
	return parts
}

func skippedElement(name string) bool {
	switch name {
	case "script", "style", "head", "template":
		return true
	}
	return false
}

func blockElement(name string) bool {
	switch name {
	case "p", "div", "br", "li", "tr", "table", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	}
	return false
}

func normalizeLines(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			lines = append(lines, strings.Join(fields, " "))
		}
	}
	return strings.Join(lines, "\n")
}
