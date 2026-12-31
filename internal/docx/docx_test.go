package docx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const documentHead = `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`

const documentTail = `</w:body></w:document>`

func archiveOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func documentOf(body string) map[string]string {
	return map[string]string{"word/document.xml": documentHead + body + documentTail}
}

func TestTextKeepsOneLinePerParagraphWithTabsAndBreaks(t *testing.T) {
	body := `<w:p><w:r><w:t>Contrat</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>Prix</w:t><w:tab/><w:t>12 euros</w:t></w:r><w:r><w:br/><w:t>net</w:t></w:r></w:p>` +
		`<w:p/>` +
		`<w:p><w:del><w:r><w:delText>ancien</w:delText></w:r></w:del><w:r><w:t>nouveau</w:t></w:r></w:p>`
	got, err := Text(archiveOf(t, documentOf(body)))
	if err != nil {
		t.Fatal(err)
	}
	want := "Contrat\nPrix\t12 euros\nnet\n\nnouveau"
	if got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
}

func TestTextKeepsTheTextAroundATextBoxAndIgnoresTabStops(t *testing.T) {
	body := `<w:p><w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr><w:r><w:t>avant</w:t></w:r>` +
		`<w:r><w:txbxContent><w:p><w:r><w:t>encadré</w:t></w:r></w:p></w:txbxContent></w:r><w:r><w:t>après</w:t></w:r></w:p>`
	got, err := Text(archiveOf(t, documentOf(body)))
	if err != nil {
		t.Fatal(err)
	}
	if want := "avant\nencadré\naprès"; got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
}

func TestTextRefusesAFileThatIsNotAnArchive(t *testing.T) {
	if _, err := Text([]byte("pas une archive")); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Text() on plain bytes = %v, want ErrUnreadable", err)
	}
}

func TestTextRefusesAnArchiveWithoutTheMainPart(t *testing.T) {
	archive := archiveOf(t, map[string]string{"word/styles.xml": "<x/>"})
	if _, err := Text(archive); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Text() without word/document.xml = %v, want ErrUnreadable", err)
	}
}

func TestTextRefusesAnArchiveWithTooManyEntries(t *testing.T) {
	files := documentOf(`<w:p><w:r><w:t>x</w:t></w:r></w:p>`)
	for index := range MaxEntries {
		files[fmt.Sprintf("extra/%d.txt", index)] = "x"
	}
	if _, err := Text(archiveOf(t, files)); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Text() with more than %d entries = %v, want ErrUnreadable", MaxEntries, err)
	}
}

func TestTextRefusesADocumentTextAboveTheBound(t *testing.T) {
	huge := documentHead + strings.Repeat("a", MaxText+1) + documentTail
	archive := archiveOf(t, map[string]string{"word/document.xml": huge})
	if _, err := Text(archive); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Text() on a main part of %d bytes = %v, want ErrTooLarge", len(huge), err)
	}
}

func TestTextNeverResolvesAnExternalEntity(t *testing.T) {
	main := `<?xml version="1.0"?>` +
		`<!DOCTYPE w:document [<!ENTITY secret SYSTEM "file:///etc/passwd">]>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body><w:p><w:r><w:t>&secret;</w:t></w:r></w:p></w:body></w:document>`
	got, err := Text(archiveOf(t, map[string]string{"word/document.xml": main}))
	if err == nil && strings.Contains(got, "root") {
		t.Fatalf("Text() resolved an external entity: %q", got)
	}
	if err != nil && !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Text() error = %v, want ErrUnreadable or no external content", err)
	}
}

func TestTextRefusesADocumentNestedTooDeep(t *testing.T) {
	deep := strings.Repeat("<w:x>", maxDepth+1) + strings.Repeat("</w:x>", maxDepth+1)
	if _, err := Text(archiveOf(t, documentOf(deep))); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Text() nested above %d levels = %v, want ErrUnreadable", maxDepth, err)
	}
}
