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

func buildOutgoing(draft Draft, attachments []attachmentBody, messageID string, at time.Time, withBcc bool) (outgoingMessage, error) {
	var envelope []string
	var header bytes.Buffer
	writeHeader := func(name, value string) {
		header.WriteString(foldHeader(name, value))
	}
	for _, field := range []struct{ name, value string }{{headerFrom, draft.From}, {headerTo, draft.To}, {headerCc, draft.Cc}, {headerBcc, draft.Bcc}} {
		if field.value == "" {
			continue
		}
		formatted, addresses, err := formatAddresses(field.value)
		if err != nil {
			return outgoingMessage{}, err
		}
		if field.name != headerFrom {
			envelope = appendMissing(envelope, addresses)
		}
		if field.name == headerBcc && !withBcc {
			continue
		}
		writeHeader(field.name, formatted)
	}
	writeHeader(headerSubject, mime.QEncoding.Encode("utf-8", draft.Subject))
	writeHeader(headerDate, at.UTC().Format(time.RFC1123Z))
	writeHeader(headerMessageID, messageID)
	if draft.InReplyTo != "" {
		writeHeader(headerInReplyTo, draft.InReplyTo)
	}
	if draft.References != "" {
		writeHeader(headerReferences, draft.References)
	}
	writeHeader(headerMIMEVersion, mimeVersion)
	if len(attachments) == 0 {
		writeHeader(headerContentType, `text/plain; charset="utf-8"`)
		writeHeader(headerTransfer, "quoted-printable")
		header.WriteString("\r\n")
		header.Write(quotedPrintable(draft.Body))
		return outgoingMessage{Envelope: envelope, Data: header.Bytes()}, nil
	}
	boundary, err := newBoundary()
	if err != nil {
		return outgoingMessage{}, err
	}
	writeHeader(headerContentType, mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": boundary}))
	header.WriteString("\r\n")
	writeBodyPart(&header, boundary, `text/plain; charset="utf-8"`, "quoted-printable", nil, quotedPrintable(draft.Body))
	for _, attachment := range attachments {
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": attachment.Name})
		contentType := mime.FormatMediaType("application/octet-stream", map[string]string{"name": attachment.Name})
		writeBodyPart(&header, boundary, contentType, "base64", []string{disposition}, wrapBase64(attachment.Data))
	}
	header.WriteString("--" + boundary + "--\r\n")
	return outgoingMessage{Envelope: envelope, Data: header.Bytes()}, nil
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
		out.WriteString(line + "\r\n")
		line = " " + word
	}
	out.WriteString(line + "\r\n")
	return out.String()
}

func appendMissing(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

func formatAddresses(list string) (string, []string, error) {
	parsed, err := mail.ParseAddressList(list)
	if err != nil {
		return "", nil, ErrBadAddress
	}
	formatted := make([]string, 0, len(parsed))
	addresses := make([]string, 0, len(parsed))
	for _, address := range parsed {
		formatted = append(formatted, address.String())
		addresses = append(addresses, address.Address)
	}
	return strings.Join(formatted, ", "), addresses, nil
}

func writeBodyPart(buffer *bytes.Buffer, boundary, contentType, transfer string, extra []string, body []byte) {
	buffer.WriteString("--" + boundary + "\r\n")
	buffer.WriteString(headerContentType + ": " + contentType + "\r\n")
	buffer.WriteString(headerTransfer + ": " + transfer + "\r\n")
	for _, line := range extra {
		buffer.WriteString(headerDisposition + ": " + line + "\r\n")
	}
	buffer.WriteString("\r\n")
	buffer.Write(body)
	buffer.WriteString("\r\n")
}

func quotedPrintable(text string) []byte {
	var buffer bytes.Buffer
	writer := quotedprintable.NewWriter(&buffer)
	_, _ = writer.Write([]byte(text))
	_ = writer.Close()
	return buffer.Bytes()
}

func wrapBase64(data []byte) []byte {
	encoded := base64.StdEncoding.EncodeToString(data)
	var buffer bytes.Buffer
	for start := 0; start < len(encoded); start += mimeBase64LineLength {
		end := min(start+mimeBase64LineLength, len(encoded))
		buffer.WriteString(encoded[start:end])
		buffer.WriteString("\r\n")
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
