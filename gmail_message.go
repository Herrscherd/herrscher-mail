package mail

import (
	"encoding/base64"
	"strings"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

func newMessage(raw rawMessage) mailbox.Message {
	message := mailbox.Message{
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
	return mailbox.WithLabels(displayed(message), raw.LabelIDs).Bounded()
}

func displayed(message mailbox.Message) mailbox.Message {
	message.From = mimetext.DisplayAddresses(message.From)
	message.Sender = mimetext.DisplayAddresses(message.Sender)
	message.ReplyTo = mimetext.DisplayAddresses(message.ReplyTo)
	message.To = mimetext.DisplayAddresses(message.To)
	message.Cc = mimetext.DisplayAddresses(message.Cc)
	message.Bcc = mimetext.DisplayAddresses(message.Bcc)
	message.Subject = mimetext.DecodeText(message.Subject)
	for index := range message.Attachments {
		message.Attachments[index].Name = mimetext.DecodeText(message.Attachments[index].Name)
	}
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

func attachmentsOf(part messagePart, found []mailbox.Attachment) []mailbox.Attachment {
	if part.Filename != "" {
		found = append(found, mailbox.Attachment{Part: part.PartID, Name: part.Filename, Type: part.MimeType, Size: part.Body.Size})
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
