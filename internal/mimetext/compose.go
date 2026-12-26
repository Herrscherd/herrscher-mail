package mimetext

import (
	"bytes"
	"encoding/base64"
	"errors"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"slices"
	"strings"
	"time"
)

const (
	mimeBase64LineLength = 76
	encodedWordBytes     = 45
	mimeVersion          = "1.0"
	maxHeaderLine        = 998
)

// File is an attachment of an outgoing message: its file name and its bytes.
type File struct {
	Name string
	Data []byte
}

// Outgoing is the neutral content of a message to compose: addresses, text, attachments and the identity the caller chose.
type Outgoing struct {
	From       string
	To         string
	Cc         string
	Bcc        string
	Subject    string
	Body       string
	InReplyTo  string
	References string
	Date       time.Time
	MessageID  string
	Boundary   string
	Files      []File
	WithBcc    bool
}

// Composed is a message ready to send: the SMTP envelope recipients and the bytes of the message.
type Composed struct {
	Envelope []string
	Data     []byte
}

// HeaderTooLongError reports a header that cannot be folded under the line limit.
type HeaderTooLongError struct {
	Header string
}

// Error describes the header that cannot be folded.
func (e HeaderTooLongError) Error() string {
	return "mimetext: header line too long: " + e.Header
}

// ErrAddressList reports an address list that net/mail does not parse.
var ErrAddressList = errors.New("mimetext: address list does not parse")

type messageHeader struct {
	bytes.Buffer

	oversized string
}

func (h *messageHeader) add(name, value string) {
	folded := foldHeader(name, value)
	if exceedsHeaderLine(folded) {
		h.oversized = name
	}
	_, _ = h.WriteString(folded)
}

func (h *messageHeader) addRecipients(outgoing Outgoing) ([]string, error) {
	var envelope []string
	for _, field := range []struct{ name, value string }{{HeaderFrom, outgoing.From}, {HeaderTo, outgoing.To}, {HeaderCc, outgoing.Cc}, {HeaderBcc, outgoing.Bcc}} {
		if field.value == "" {
			continue
		}
		formatted, err := formatAddresses(field.value)
		if err != nil {
			return nil, err
		}
		if field.name != HeaderFrom {
			envelope = appendMissing(envelope, formatted.addresses)
		}
		if field.name == HeaderBcc && !outgoing.WithBcc {
			continue
		}
		h.add(field.name, formatted.header)
	}
	return envelope, nil
}

// Compose turns the neutral content of a message into its envelope and its bytes.
func Compose(outgoing Outgoing) (Composed, error) {
	var header messageHeader
	envelope, err := header.addRecipients(outgoing)
	if err != nil {
		return Composed{}, err
	}
	header.add(HeaderSubject, encodedSubject(outgoing.Subject))
	header.add(HeaderDate, outgoing.Date.UTC().Format(time.RFC1123Z))
	header.add(HeaderMessageID, outgoing.MessageID)
	if outgoing.InReplyTo != "" {
		header.add(HeaderInReplyTo, outgoing.InReplyTo)
	}
	if outgoing.References != "" {
		header.add(HeaderReferences, outgoing.References)
	}
	if header.oversized != "" {
		return Composed{}, HeaderTooLongError{Header: header.oversized}
	}
	header.add(headerMIMEVersion, mimeVersion)
	body, err := quotedPrintable(outgoing.Body)
	if err != nil {
		return Composed{}, err
	}
	if len(outgoing.Files) == 0 {
		header.add(headerContentType, `text/plain; charset="utf-8"`)
		header.add(headerTransfer, "quoted-printable")
		_, _ = header.WriteString("\r\n")
		_, _ = header.Write(body)
		return Composed{Envelope: envelope, Data: header.Bytes()}, nil
	}
	header.add(headerContentType, mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": outgoing.Boundary}))
	_, _ = header.WriteString("\r\n")
	writeBodyPart(&header.Buffer, outgoing.Boundary, `text/plain; charset="utf-8"`, "quoted-printable", nil, body)
	writeAttachmentParts(&header.Buffer, outgoing.Boundary, outgoing.Files)
	_, _ = header.WriteString("--" + outgoing.Boundary + "--\r\n")
	return Composed{Envelope: envelope, Data: header.Bytes()}, nil
}

func encodedSubject(subject string) string {
	encoded := mime.QEncoding.Encode("utf-8", subject)
	if encoded != subject || DecodeText(subject) == subject {
		return encoded
	}
	var words []string
	for chunk := range slices.Chunk([]byte(subject), encodedWordBytes) {
		words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString(chunk)+"?=")
	}
	return strings.Join(words, " ")
}

func writeAttachmentParts(buffer *bytes.Buffer, boundary string, files []File) {
	for _, file := range files {
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})
		contentType := mime.FormatMediaType("application/octet-stream", map[string]string{"name": file.Name})
		writeBodyPart(buffer, boundary, contentType, "base64", []string{disposition}, wrapBase64(file.Data))
	}
}

func foldHeader(name, value string) string {
	var out strings.Builder
	line := name + ":"
	for _, word := range strings.Split(value, " ") {
		next := line + " " + word
		if len(next) <= maxHeaderLine || line == name+":" {
			line = next
			continue
		}
		_, _ = out.WriteString(line + "\r\n")
		line = " " + word
	}
	_, _ = out.WriteString(line + "\r\n")
	return out.String()
}

func exceedsHeaderLine(folded string) bool {
	for line := range strings.SplitSeq(folded, "\r\n") {
		if len(line) > maxHeaderLine {
			return true
		}
	}
	return false
}

func appendMissing(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

type formattedAddresses struct {
	header    string
	addresses []string
}

func formatAddresses(list string) (formattedAddresses, error) {
	parsed, err := mail.ParseAddressList(list)
	if err != nil {
		return formattedAddresses{}, ErrAddressList
	}
	formatted := make([]string, 0, len(parsed))
	addresses := make([]string, 0, len(parsed))
	for _, address := range parsed {
		formatted = append(formatted, address.String())
		addresses = append(addresses, address.Address)
	}
	return formattedAddresses{header: strings.Join(formatted, ", "), addresses: addresses}, nil
}

func writeBodyPart(buffer *bytes.Buffer, boundary, contentType, transfer string, extra []string, body []byte) {
	_, _ = buffer.WriteString("--" + boundary + "\r\n")
	_, _ = buffer.WriteString(headerContentType + ": " + contentType + "\r\n")
	_, _ = buffer.WriteString(headerTransfer + ": " + transfer + "\r\n")
	for _, line := range extra {
		_, _ = buffer.WriteString(headerDisposition + ": " + line + "\r\n")
	}
	_, _ = buffer.WriteString("\r\n")
	_, _ = buffer.Write(body)
	_, _ = buffer.WriteString("\r\n")
}

func quotedPrintable(text string) ([]byte, error) {
	var buffer bytes.Buffer
	writer := quotedprintable.NewWriter(&buffer)
	if _, err := writer.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func wrapBase64(data []byte) []byte {
	encoded := base64.StdEncoding.EncodeToString(data)
	var buffer bytes.Buffer
	for start := 0; start < len(encoded); start += mimeBase64LineLength {
		end := min(start+mimeBase64LineLength, len(encoded))
		_, _ = buffer.WriteString(encoded[start:end])
		_, _ = buffer.WriteString("\r\n")
	}
	return buffer.Bytes()
}
