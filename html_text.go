package mail

import (
	"strings"

	"golang.org/x/net/html"
)

func htmlText(markup string) string {
	if markup == "" {
		return ""
	}
	root, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return ""
	}
	var parts []string
	writeText(&parts, root)
	return normalizeLines(strings.Join(parts, ""))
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

func writeText(parts *[]string, node *html.Node) {
	if node.Type == html.ElementNode && skippedElement(node.Data) {
		return
	}
	if node.Type == html.TextNode {
		*parts = append(*parts, node.Data)
	}
	block := node.Type == html.ElementNode && blockElement(node.Data)
	if block {
		*parts = append(*parts, "\n")
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		writeText(parts, child)
	}
	if block {
		*parts = append(*parts, "\n")
	}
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
