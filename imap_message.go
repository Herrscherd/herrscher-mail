package mail

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
)

const (
	mimeMaxDepth  = 8
	mimeMaxParts  = 200
	mimeTextBytes = 1 << 20
)

var errMIMEBroken = errors.New("the MIME structure of the message is broken")

type mimeWalk struct {
	parts       int
	text        string
	textSeen    bool
	html        string
	htmlSeen    bool
	attachments []Attachment
	truncated   bool
}

func buildIMAPMessage(identity string, raw []byte, rawTruncated bool, labels []string, internal time.Time) Message {
	header, body, headerErr := readEntity(raw)
	message := headerFields(identity, header, labels, internal)
	walk := &mimeWalk{}
	var walkErr error
	if headerErr == nil {
		walkErr = walk.walk(header, body, "", 0)
	}
	text := walk.text
	if !walk.textSeen && walk.htmlSeen {
		text = htmlText(walk.html)
	}
	message.Body = text
	message.Snippet, _ = clip(strings.Join(strings.Fields(text), " "), maxSnippetBytes)
	message.Attachments = walk.attachments
	message.Truncated = rawTruncated || walk.truncated || walkErr != nil || headerErr != nil
	return message.displayed().bounded()
}

func headerOnlyMessage(identity string, raw []byte, labels []string, internal time.Time) Message {
	header, _, headerErr := readEntity(raw)
	message := headerFields(identity, header, labels, internal).displayed().bounded()
	message.Truncated = message.Truncated || headerErr != nil
	return message
}

func readEntity(raw []byte) (textproto.MIMEHeader, io.Reader, error) {
	reader := bufio.NewReader(bytes.NewReader(raw))
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	return header, reader, err
}

func headerFields(identity string, header textproto.MIMEHeader, labels []string, internal time.Time) Message {
	field := func(name string) string {
		return strings.Join(header.Values(name), ", ")
	}
	date, err := mail.ParseDate(field("Date"))
	if err != nil {
		date = internal
	}
	message := Message{
		ID:         identity,
		Thread:     threadOf(identity, field("References"), field("In-Reply-To"), field("Message-Id")),
		From:       field("From"),
		Sender:     field("Sender"),
		ReplyTo:    field("Reply-To"),
		To:         field("To"),
		Cc:         field("Cc"),
		Bcc:        field("Bcc"),
		Subject:    field("Subject"),
		MessageID:  field("Message-Id"),
		InReplyTo:  field("In-Reply-To"),
		References: field("References"),
		Date:       date.UTC(),

		AutoSubmitted: field(headerAutoSubmitted),
		ContentType:   mediaTypeOf(header),
	}
	return withLabels(message, labels)
}

func mediaTypeOf(header textproto.MIMEHeader) string {
	mediaType, _, err := mime.ParseMediaType(header.Get(headerContentType))
	if err != nil {
		return ""
	}
	return mediaType
}

func threadOf(identity, references, inReplyTo, messageID string) string {
	root := firstMessageID(references)
	if root == "" {
		root = firstMessageID(inReplyTo)
	}
	if root == "" {
		root = firstMessageID(messageID)
	}
	if root == "" {
		return identity
	}
	return "t" + fingerprint(root)
}

func fingerprint(messageID string) string {
	sum := sha256.Sum256([]byte(messageID))
	return hex.EncodeToString(sum[:16])
}

func firstMessageID(text string) string {
	start := strings.IndexByte(text, '<')
	if start < 0 {
		return ""
	}
	end := strings.IndexByte(text[start:], '>')
	if end < 0 {
		return ""
	}
	return text[start : start+end+1]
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
		if w.parts >= mimeMaxParts {
			w.truncated = true
			return nil
		}
		w.parts++
		if err := w.walk(part.Header, part, childPath(path, index), depth+1); err != nil {
			return err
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
	if len(w.attachments) >= maxAttachments {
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
		return decodeText(params["filename"])
	}
	if name := typeParams["name"]; name != "" {
		return decodeText(name)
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
