package mail

import (
	"net/mail"
	"net/textproto"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const mimeMaxParts = 200

func buildIMAPMessage(identity string, raw []byte, rawTruncated bool, labels []string, internal time.Time) mailbox.Message {
	header, body, headerErr := mimetext.ReadEntity(raw)
	message := headerFields(identity, header, labels, internal)
	var content mimetext.Content
	var walkErr error
	if headerErr == nil {
		content, walkErr = mimetext.Walk(header, body, mimetext.Limits{Parts: mimeMaxParts, Attachments: mailbox.MaxAttachments})
	}
	message.Body = content.Text
	message.Snippet = mailbox.Snippet(content.Text)
	message.Attachments = imapAttachments(content.Attachments)
	message.Truncated = rawTruncated || content.Truncated || walkErr != nil || headerErr != nil
	return displayed(message).Bounded()
}

func imapAttachments(parts []mimetext.Attachment) []mailbox.Attachment {
	var attachments []mailbox.Attachment
	for _, part := range parts {
		attachments = append(attachments, mailbox.Attachment{Part: part.Part, Name: part.Name, Type: part.Type, Size: part.Size})
	}
	return attachments
}

func headerOnlyMessage(identity string, raw []byte, labels []string, internal time.Time) mailbox.Message {
	header, _, headerErr := mimetext.ReadEntity(raw)
	message := displayed(headerFields(identity, header, labels, internal)).Bounded()
	message.Truncated = message.Truncated || headerErr != nil
	return message
}

func headerFields(identity string, header textproto.MIMEHeader, labels []string, internal time.Time) mailbox.Message {
	field := func(name string) string {
		return strings.Join(header.Values(name), ", ")
	}
	date, err := mail.ParseDate(field(mimetext.HeaderDate))
	if err != nil {
		date = internal
	}
	message := mailbox.Message{
		ID:         identity,
		Thread:     mailbox.ThreadOf(identity, field(mimetext.HeaderReferences), field(mimetext.HeaderInReplyTo), field(mimetext.HeaderMessageID)),
		From:       field(mimetext.HeaderFrom),
		Sender:     field(mimetext.HeaderSender),
		ReplyTo:    field(mimetext.HeaderReplyTo),
		To:         field(mimetext.HeaderTo),
		Cc:         field(mimetext.HeaderCc),
		Bcc:        field(mimetext.HeaderBcc),
		Subject:    field(mimetext.HeaderSubject),
		MessageID:  field(mimetext.HeaderMessageID),
		InReplyTo:  field(mimetext.HeaderInReplyTo),
		References: field(mimetext.HeaderReferences),
		Date:       date.UTC(),

		AutoSubmitted: field(mimetext.HeaderAutoSubmitted),
		ContentType:   mimetext.MediaType(header),
	}
	return mailbox.WithLabels(message, labels)
}
