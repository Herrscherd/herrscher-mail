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
		defer func() { _ = reader.Close() }()
		raw, err := io.ReadAll(io.LimitReader(reader, MaxText+1))
		if err != nil {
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
	var lines []string
	var current strings.Builder
	inParagraph, inText := false, false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", ErrUnreadable
		}
		switch element := token.(type) {
		case xml.StartElement:
			if element.Name.Space != wordNS {
				continue
			}
			switch element.Name.Local {
			case "p":
				inParagraph = true
				current.Reset()
			case "t":
				inText = true
			case "tab":
				_ = current.WriteByte('\t')
			case "br":
				_ = current.WriteByte('\n')
			}
		case xml.EndElement:
			if element.Name.Space != wordNS {
				continue
			}
			switch element.Name.Local {
			case "p":
				if inParagraph {
					lines = append(lines, current.String())
				}
				inParagraph = false
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				_, _ = current.Write(element)
			}
		}
	}
	return strings.Join(lines, "\n"), nil
}
