package mail

import (
	"encoding/base64"
	"slices"
	"strings"

	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	gmailUnread  = "UNREAD"
	gmailStarred = "STARRED"
)

func newMessage(raw rawMessage) Message {
	message := Message{
		ID:            raw.ID,
		Thread:        raw.ThreadID,
		From:          raw.headerValue(mimetext.HeaderFrom),
		Sender:        raw.headerValue(mimetext.HeaderSender),
		ReplyTo:       raw.headerValue(mimetext.HeaderReplyTo),
		To:            raw.headerValue(mimetext.HeaderTo),
		Cc:            raw.headerValue(mimetext.HeaderCc),
		Bcc:           raw.headerValue(mimetext.HeaderBcc),
		Subject:       raw.headerValue(mimetext.HeaderSubject),
		MessageID:     raw.headerValue(mimetext.HeaderMessageID),
		InReplyTo:     raw.headerValue(mimetext.HeaderInReplyTo),
		References:    raw.headerValue(mimetext.HeaderReferences),
		AutoSubmitted: raw.headerValue(mimetext.HeaderAutoSubmitted),
		ContentType:   raw.Payload.MimeType,
		Date:          raw.date(),
		Snippet:       raw.Snippet,
		Body:          bodyOf(raw.Payload),
		Attachments:   attachmentsOf(raw.Payload, nil),
	}
	return withLabels(message.displayed(), raw.LabelIDs).bounded()
}

func (m Message) displayed() Message {
	m.From = mimetext.DisplayAddresses(m.From)
	m.Sender = mimetext.DisplayAddresses(m.Sender)
	m.ReplyTo = mimetext.DisplayAddresses(m.ReplyTo)
	m.To = mimetext.DisplayAddresses(m.To)
	m.Cc = mimetext.DisplayAddresses(m.Cc)
	m.Bcc = mimetext.DisplayAddresses(m.Bcc)
	m.Subject = mimetext.DecodeText(m.Subject)
	for index := range m.Attachments {
		m.Attachments[index].Name = mimetext.DecodeText(m.Attachments[index].Name)
	}
	return m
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
	return mimetext.HTMLText(firstPart(payload, "text/html"))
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
