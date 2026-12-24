package mail

import (
	"encoding/base64"
	"slices"
	"strings"
)

const (
	gmailUnread  = "UNREAD"
	gmailStarred = "STARRED"
)

func newMessage(raw rawMessage) Message {
	message := Message{
		ID:          raw.ID,
		Thread:      raw.ThreadID,
		From:        raw.headerValue(headerFrom),
		Sender:      raw.headerValue(headerSender),
		ReplyTo:     raw.headerValue(headerReplyTo),
		To:          raw.headerValue(headerTo),
		Cc:          raw.headerValue(headerCc),
		Bcc:         raw.headerValue(headerBcc),
		Subject:     raw.headerValue(headerSubject),
		MessageID:   raw.headerValue(headerMessageID),
		InReplyTo:   raw.headerValue(headerInReplyTo),
		References:  raw.headerValue(headerReferences),
		Date:        raw.date(),
		Snippet:     raw.Snippet,
		Body:        bodyOf(raw.Payload),
		Attachments: attachmentsOf(raw.Payload, nil),
	}
	return withLabels(message, raw.LabelIDs).bounded()
}

func withLabels(message Message, labelIDs []string) Message {
	message.LabelIDs = labelIDs
	message.Unread = slices.Contains(labelIDs, gmailUnread)
	message.Starred = slices.Contains(labelIDs, gmailStarred)
	return message
}

func bodyOf(payload messagePart) string {
	if text := firstPart(payload, "text/plain"); text != "" {
		return text
	}
	return htmlText(firstPart(payload, "text/html"))
}

func firstPart(part messagePart, mimeType string) string {
	if part.MimeType == mimeType && part.Filename == "" && part.Body.Data != "" {
		return decodeBody(part.Body.Data)
	}
	for _, child := range part.Parts {
		if text := firstPart(child, mimeType); text != "" {
			return text
		}
	}
	return ""
}

func attachmentsOf(part messagePart, found []Attachment) []Attachment {
	if part.Filename != "" {
		found = append(found, Attachment{Part: part.PartID, Name: part.Filename, Type: part.MimeType, Size: part.Body.Size})
	}
	for _, child := range part.Parts {
		found = attachmentsOf(child, found)
	}
	return found
}

func decodeBody(data string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(data, "="))
	if err != nil {
		return ""
	}
	return string(decoded)
}
