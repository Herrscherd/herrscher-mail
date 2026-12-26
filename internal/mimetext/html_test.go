package mimetext

import (
	"strings"
	"testing"
)

func TestDeeplyNestedHTMLKeepsItsText(t *testing.T) {
	markup := strings.Repeat("<div>", 10000) + "texte utile" + strings.Repeat("</div>", 10000)
	if got := HTMLText(markup); !strings.Contains(got, "texte utile") {
		t.Fatalf("HTMLText lost the text of a deeply nested message")
	}
}
