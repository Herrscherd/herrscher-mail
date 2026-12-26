package mail

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	headerMIMEVersion    = "MIME-Version"
	headerContentType    = "Content-Type"
	headerTransfer       = "Content-Transfer-Encoding"
	headerDisposition    = "Content-Disposition"
	mimeBase64LineLength = 76
	encodedWordBytes     = 45
	fallbackMessageHost  = "herrscher.invalid"
	mimeVersion          = "1.0"
	mimeBoundaryPrefix   = "herrscher-"
)

type attachmentBody struct {
	Name string
	Data []byte
}

type outgoingMessage struct {
	Envelope []string
	Data     []byte
}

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

func (h *messageHeader) addRecipients(draft Draft, withBcc bool) ([]string, error) {
	var envelope []string
	for _, field := range []struct{ name, value string }{{headerFrom, draft.From}, {headerTo, draft.To}, {headerCc, draft.Cc}, {headerBcc, draft.Bcc}} {
		if field.value == "" {
			continue
		}
		formatted, err := formatAddresses(field.value)
		if err != nil {
			return nil, err
		}
		if field.name != headerFrom {
			envelope = appendMissing(envelope, formatted.addresses)
		}
		if field.name == headerBcc && !withBcc {
			continue
		}
		h.add(field.name, formatted.header)
	}
	return envelope, nil
}

func encodedSubject(subject string) string {
	encoded := mime.QEncoding.Encode("utf-8", subject)
	if encoded != subject || mimetext.DecodeText(subject) == subject {
		return encoded
	}
	var words []string
	for chunk := range slices.Chunk([]byte(subject), encodedWordBytes) {
		words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString(chunk)+"?=")
	}
	return strings.Join(words, " ")
}

func buildOutgoing(draft Draft, attachments []attachmentBody, messageID string, sentAt time.Time, withBcc bool) (outgoingMessage, error) {
	var header messageHeader
	envelope, err := header.addRecipients(draft, withBcc)
	if err != nil {
		return outgoingMessage{}, err
	}
	header.add(headerSubject, encodedSubject(draft.Subject))
	header.add(headerDate, sentAt.UTC().Format(time.RFC1123Z))
	header.add(headerMessageID, messageID)
	if draft.InReplyTo != "" {
		header.add(headerInReplyTo, draft.InReplyTo)
	}
	if draft.References != "" {
		header.add(headerReferences, draft.References)
	}
	if header.oversized != "" {
		return outgoingMessage{}, fieldError{field: header.oversized}
	}
	header.add(headerMIMEVersion, mimeVersion)
	body, err := quotedPrintable(draft.Body)
	if err != nil {
		return outgoingMessage{}, err
	}
	if len(attachments) == 0 {
		header.add(headerContentType, `text/plain; charset="utf-8"`)
		header.add(headerTransfer, "quoted-printable")
		_, _ = header.WriteString("\r\n")
		_, _ = header.Write(body)
		return outgoingMessage{Envelope: envelope, Data: header.Bytes()}, nil
	}
	boundary, err := newBoundary()
	if err != nil {
		return outgoingMessage{}, err
	}
	header.add(headerContentType, mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": boundary}))
	_, _ = header.WriteString("\r\n")
	writeBodyPart(&header.Buffer, boundary, `text/plain; charset="utf-8"`, "quoted-printable", nil, body)
	writeAttachmentParts(&header.Buffer, boundary, attachments)
	_, _ = header.WriteString("--" + boundary + "--\r\n")
	return outgoingMessage{Envelope: envelope, Data: header.Bytes()}, nil
}

func writeAttachmentParts(buffer *bytes.Buffer, boundary string, attachments []attachmentBody) {
	for _, attachment := range attachments {
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": attachment.Name})
		contentType := mime.FormatMediaType("application/octet-stream", map[string]string{"name": attachment.Name})
		writeBodyPart(buffer, boundary, contentType, "base64", []string{disposition}, wrapBase64(attachment.Data))
	}
}

const maxHeaderLine = 998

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
		return formattedAddresses{}, ErrBadAddress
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

func newBoundary() (string, error) {
	identifier, err := newDraftID()
	if err != nil {
		return "", err
	}
	return mimeBoundaryPrefix + identifier, nil
}

func newMessageID(from string) (string, error) {
	identifier, err := newDraftID()
	if err != nil {
		return "", err
	}
	host := fallbackMessageHost
	if address, parseErr := mail.ParseAddress(from); parseErr == nil {
		if at := strings.LastIndexByte(address.Address, '@'); at >= 0 && at < len(address.Address)-1 {
			host = address.Address[at+1:]
		}
	}
	return fmt.Sprintf("<%s@%s>", identifier, host), nil
}
