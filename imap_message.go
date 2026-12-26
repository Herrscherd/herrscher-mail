package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"net/mail"
	"net/textproto"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const mimeMaxParts = 200

func buildIMAPMessage(identity string, raw []byte, rawTruncated bool, labels []string, internal time.Time) Message {
	header, body, headerErr := mimetext.ReadEntity(raw)
	message := headerFields(identity, header, labels, internal)
	var content mimetext.Content
	var walkErr error
	if headerErr == nil {
		content, walkErr = mimetext.Walk(header, body, mimetext.Limits{Parts: mimeMaxParts, Attachments: maxAttachments})
	}
	message.Body = content.Text
	message.Snippet, _ = clip(strings.Join(strings.Fields(content.Text), " "), maxSnippetBytes)
	message.Attachments = imapAttachments(content.Attachments)
	message.Truncated = rawTruncated || content.Truncated || walkErr != nil || headerErr != nil
	return message.displayed().bounded()
}

func imapAttachments(parts []mimetext.Attachment) []Attachment {
	var attachments []Attachment
	for _, part := range parts {
		attachments = append(attachments, Attachment{Part: part.Part, Name: part.Name, Type: part.Type, Size: part.Size})
	}
	return attachments
}

func headerOnlyMessage(identity string, raw []byte, labels []string, internal time.Time) Message {
	header, _, headerErr := mimetext.ReadEntity(raw)
	message := headerFields(identity, header, labels, internal).displayed().bounded()
	message.Truncated = message.Truncated || headerErr != nil
	return message
}

func headerFields(identity string, header textproto.MIMEHeader, labels []string, internal time.Time) Message {
	field := func(name string) string {
		return strings.Join(header.Values(name), ", ")
	}
	date, err := mail.ParseDate(field(mimetext.HeaderDate))
	if err != nil {
		date = internal
	}
	message := Message{
		ID:         identity,
		Thread:     threadOf(identity, field(mimetext.HeaderReferences), field(mimetext.HeaderInReplyTo), field(mimetext.HeaderMessageID)),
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
	return withLabels(message, labels)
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
