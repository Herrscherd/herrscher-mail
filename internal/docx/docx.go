// Package docx reads the paragraphs of a Word document within bounds on its entries and its text.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

const (
	// MaxEntries is the most entries of the archive the reader accepts.
	MaxEntries = 1000
	// MaxText is the most bytes of the main part of the document the reader decompresses.
	MaxText = 8 << 20

	maxDepth = 256
	mainPart = "word/document.xml"
	wordNS   = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
)

var (
	// ErrUnreadable reports a file that is not a Word document the reader can parse.
	ErrUnreadable = errors.New("the Word document cannot be read")
	// ErrTooLarge reports a document whose main part decompresses above MaxText.
	ErrTooLarge = errors.New("the Word document text is larger than the reader accepts")
)

// Text returns the paragraphs of a Word document, one per line, tabs and line breaks kept.
func Text(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) > MaxEntries {
		return "", ErrUnreadable
	}
	raw, err := mainPartOf(archive)
	if err != nil {
		return "", err
	}
	return paragraphs(raw)
}

func mainPartOf(archive *zip.Reader) ([]byte, error) {
	for _, file := range archive.File {
		if file.Name != mainPart {
			continue
		}
		if file.UncompressedSize64 > MaxText {
			return nil, ErrTooLarge
		}
		reader, err := file.Open()
		if err != nil {
			return nil, ErrUnreadable
		}
		raw, err := io.ReadAll(io.LimitReader(reader, MaxText+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil {
			return nil, ErrUnreadable
		}
		if len(raw) > MaxText {
			return nil, ErrTooLarge
		}
		return raw, nil
	}
	return nil, ErrUnreadable
}

func paragraphs(raw []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var walker paragraphWalker
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", ErrUnreadable
		}
		walker.feed(token)
		if walker.depth > maxDepth {
			return "", ErrUnreadable
		}
	}
	return strings.Join(walker.lines, "\n"), nil
}

type paragraphWalker struct {
	lines   []string
	current strings.Builder
	runs    int
	depth   int
	inText  bool
}

func (w *paragraphWalker) feed(token xml.Token) {
	switch element := token.(type) {
	case xml.StartElement:
		w.depth++
		if element.Name.Space == wordNS {
			w.start(element.Name.Local)
		}
	case xml.EndElement:
		w.depth--
		if element.Name.Space == wordNS {
			w.end(element.Name.Local)
		}
	case xml.CharData:
		if w.inText {
			_, _ = w.current.Write(element)
		}
	}
}

func (w *paragraphWalker) start(name string) {
	switch name {
	case "p":
		if w.current.Len() > 0 {
			w.flush()
		}
	case "r":
		w.runs++
	case "t":
		w.inText = true
	case "tab":
		w.mark('\t')
	case "br":
		w.mark('\n')
	}
}

func (w *paragraphWalker) mark(separator byte) {
	if w.runs > 0 {
		_ = w.current.WriteByte(separator)
	}
}

func (w *paragraphWalker) flush() {
	w.lines = append(w.lines, w.current.String())
	w.current.Reset()
}

func (w *paragraphWalker) end(name string) {
	switch name {
	case "p":
		w.flush()
	case "r":
		w.runs--
	case "t":
		w.inText = false
	}
}
