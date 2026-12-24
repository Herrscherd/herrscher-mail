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
)

const (
	headerMIMEVersion    = "MIME-Version"
	headerContentType    = "Content-Type"
	headerTransfer       = "Content-Transfer-Encoding"
	headerDisposition    = "Content-Disposition"
	mimeBase64LineLength = 76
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

func buildOutgoing(draft Draft, attachments []attachmentBody, messageID string, sentAt time.Time, withBcc bool) (outgoingMessage, error) {
	var envelope []string
	var header bytes.Buffer
	var oversized string
	writeHeader := func(name, value string) {
		folded := foldHeader(name, value)
		if exceedsHeaderLine(folded) {
			oversized = name
		}
		_, _ = header.WriteString(folded)
	}
	for _, field := range []struct{ name, value string }{{headerFrom, draft.From}, {headerTo, draft.To}, {headerCc, draft.Cc}, {headerBcc, draft.Bcc}} {
		if field.value == "" {
			continue
		}
		formatted, err := formatAddresses(field.value)
		if err != nil {
			return outgoingMessage{}, err
		}
		if field.name != headerFrom {
			envelope = appendMissing(envelope, formatted.addresses)
		}
		if field.name == headerBcc && !withBcc {
			continue
		}
		writeHeader(field.name, formatted.header)
	}
	writeHeader(headerSubject, mime.QEncoding.Encode("utf-8", draft.Subject))
	writeHeader(headerDate, sentAt.UTC().Format(time.RFC1123Z))
	writeHeader(headerMessageID, messageID)
	if draft.InReplyTo != "" {
		writeHeader(headerInReplyTo, draft.InReplyTo)
	}
	if draft.References != "" {
		writeHeader(headerReferences, draft.References)
	}
	if oversized != "" {
		return outgoingMessage{}, fieldError{field: oversized}
	}
	writeHeader(headerMIMEVersion, mimeVersion)
	body, err := quotedPrintable(draft.Body)
	if err != nil {
		return outgoingMessage{}, err
	}
	if len(attachments) == 0 {
		writeHeader(headerContentType, `text/plain; charset="utf-8"`)
		writeHeader(headerTransfer, "quoted-printable")
		_, _ = header.WriteString("\r\n")
		_, _ = header.Write(body)
		return outgoingMessage{Envelope: envelope, Data: header.Bytes()}, nil
	}
	boundary, err := newBoundary()
	if err != nil {
		return outgoingMessage{}, err
	}
	writeHeader(headerContentType, mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": boundary}))
	_, _ = header.WriteString("\r\n")
	writeBodyPart(&header, boundary, `text/plain; charset="utf-8"`, "quoted-printable", nil, body)
	writeAttachmentParts(&header, boundary, attachments)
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
