package mimetext

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

const (
	mimeMaxDepth  = 8
	mimeTextBytes = 1 << 20
)

var errMIMEBroken = errors.New("the MIME structure of the message is broken")

// Attachment is a part kept as a file: its path in the MIME tree, its name, its type and its size.
type Attachment struct {
	Part string
	Name string
	Type string
	Size int64
}

// Limits bounds a walk: how many parts and how many attachments it reads before it marks the content truncated.
type Limits struct {
	Parts       int
	Attachments int
}

// Content is what a walk keeps of a message body: its readable text, its attachments and whether something was cut.
type Content struct {
	Text        string
	Attachments []Attachment
	Truncated   bool
}

type mimeWalk struct {
	limits      Limits
	parts       int
	text        string
	textSeen    bool
	html        string
	htmlSeen    bool
	attachments []Attachment
	truncated   bool
}

// ReadEntity splits raw into its header and a reader positioned at its body.
func ReadEntity(raw []byte) (textproto.MIMEHeader, io.Reader, error) {
	reader := bufio.NewReader(bytes.NewReader(raw))
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	return header, reader, err
}

// MediaType returns the media type declared by the Content-Type header, or an empty string when it cannot be read.
func MediaType(header textproto.MIMEHeader) string {
	mediaType, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return mediaType
}

// Walk reads the MIME tree of a body and returns its readable text and attachments, with the bounds it hit.
func Walk(header textproto.MIMEHeader, body io.Reader, limits Limits) (Content, error) {
	walk := &mimeWalk{limits: limits}
	err := walk.walk(header, body, "", 0)
	text := walk.text
	if !walk.textSeen && walk.htmlSeen {
		text = HTMLText(walk.html)
	}
	return Content{Text: text, Attachments: walk.attachments, Truncated: walk.truncated}, err
}

func (w *mimeWalk) walk(header textproto.MIMEHeader, body io.Reader, path string, depth int) error {
	if depth > mimeMaxDepth {
		return errMIMEBroken
	}
	mediaType, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || mediaType == "" {
		mediaType, params = "text/plain", nil
	}
	if strings.HasPrefix(mediaType, "multipart/") {
		return w.multipart(params["boundary"], body, path, depth)
	}
	decoded := transferDecoded(header.Get("Content-Transfer-Encoding"), body)
	name := partName(header, params)
	if isAttachment(header, name) {
		return w.attach(path, name, mediaType, decoded)
	}
	switch {
	case mediaType == "text/plain" && !w.textSeen:
		text, textErr := w.readText(params, decoded)
		w.text, w.textSeen = text, textErr == nil
		return textErr
	case mediaType == "text/html" && !w.htmlSeen:
		markup, markupErr := w.readText(params, decoded)
		w.html, w.htmlSeen = markup, markupErr == nil
		return markupErr
	}
	_, err = io.Copy(io.Discard, decoded)
	return err
}

func (w *mimeWalk) multipart(boundary string, body io.Reader, path string, depth int) error {
	if boundary == "" {
		return errMIMEBroken
	}
	reader := multipart.NewReader(body, boundary)
	for index := 1; ; index++ {
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errMIMEBroken
		}
		if w.parts >= w.limits.Parts {
			w.truncated = true
			return nil
		}
		w.parts++
		if walkErr := w.walk(part.Header, part, childPath(path, index), depth+1); walkErr != nil {
			return walkErr
		}
	}
}

func childPath(parent string, index int) string {
	if parent == "" {
		return strconv.Itoa(index)
	}
	return parent + "." + strconv.Itoa(index)
}

func (w *mimeWalk) attach(path, name, mediaType string, body io.Reader) error {
	size, err := io.Copy(io.Discard, body)
	if path == "" {
		path = "1"
	}
	if len(w.attachments) >= w.limits.Attachments {
		w.truncated = true
		return err
	}
	w.attachments = append(w.attachments, Attachment{Part: path, Name: name, Type: mediaType, Size: size})
	return err
}

func (w *mimeWalk) readText(params map[string]string, body io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(body, mimeTextBytes+1))
	if err != nil {
		return "", err
	}
	text := decodeCharset(params["charset"], w.bounded(raw))
	return string(w.bounded([]byte(text))), nil
}

func (w *mimeWalk) bounded(data []byte) []byte {
	if len(data) > mimeTextBytes {
		w.truncated = true
		return data[:mimeTextBytes]
	}
	return data
}

func decodeCharset(label string, raw []byte) string {
	if label == "" || strings.EqualFold(label, "utf-8") || strings.EqualFold(label, "us-ascii") {
		return string(raw)
	}
	if strict, err := strictCharsetReader(label, bytes.NewReader(raw)); err == nil {
		if decoded, readErr := io.ReadAll(strict); readErr == nil {
			return string(decoded)
		}
	}
	lenient, err := charset.NewReaderLabel(label, bytes.NewReader(raw))
	if err != nil {
		return string(raw)
	}
	decoded, err := io.ReadAll(lenient)
	if err != nil {
		return string(raw)
	}
	return string(decoded)
}

func transferDecoded(encoding string, body io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		return quotedprintable.NewReader(body)
	}
	return body
}

func partName(header textproto.MIMEHeader, typeParams map[string]string) string {
	if _, params, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		return DecodeText(params["filename"])
	}
	if name := typeParams["name"]; name != "" {
		return DecodeText(name)
	}
	return ""
}

func isAttachment(header textproto.MIMEHeader, name string) bool {
	return strings.EqualFold(dispositionType(header.Get("Content-Disposition")), "attachment") || name != ""
}

func dispositionType(value string) string {
	disposition, _, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return disposition
}
