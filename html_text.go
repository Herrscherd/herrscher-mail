package mail

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	skippedElements = map[atom.Atom]bool{atom.Script: true, atom.Style: true, atom.Head: true, atom.Template: true}
	blockElements   = map[atom.Atom]bool{
		atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true, atom.Table: true,
		atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	}
)

func htmlText(markup string) string {
	if markup == "" {
		return ""
	}
	root, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return ""
	}
	var builder strings.Builder
	writeText(&builder, root)
	return normalizeLines(builder.String())
}

func writeText(builder *strings.Builder, node *html.Node) {
	if node.Type == html.ElementNode && skippedElements[node.DataAtom] {
		return
	}
	if node.Type == html.TextNode {
		builder.WriteString(node.Data)
	}
	block := node.Type == html.ElementNode && blockElements[node.DataAtom]
	if block {
		builder.WriteByte('\n')
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		writeText(builder, child)
	}
	if block {
		builder.WriteByte('\n')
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
