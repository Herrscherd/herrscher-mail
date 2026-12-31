package gmail

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type messagePart struct {
	PartID   string        `json:"partId"`
	MimeType string        `json:"mimeType"`
	Filename string        `json:"filename"`
	Headers  []header      `json:"headers"`
	Body     partBody      `json:"body"`
	Parts    []messagePart `json:"parts"`
}

type partBody struct {
	AttachmentID string `json:"attachmentId"`
	Data         string `json:"data"`
	Size         int64  `json:"size"`
}

type rawMessage struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"threadId"`
	LabelIDs     []string    `json:"labelIds"`
	Snippet      string      `json:"snippet"`
	InternalDate string      `json:"internalDate"`
	Payload      messagePart `json:"payload"`
}

type messageRef struct {
	ID       string   `json:"id"`
	LabelIDs []string `json:"labelIds"`
}

type idPage struct {
	Messages      []messageRef `json:"messages"`
	NextPageToken string       `json:"nextPageToken"`
}

type historyRecord struct {
	MessagesAdded   []historyItem `json:"messagesAdded"`
	MessagesDeleted []historyItem `json:"messagesDeleted"`
	LabelsAdded     []historyItem `json:"labelsAdded"`
	LabelsRemoved   []historyItem `json:"labelsRemoved"`
}

type historyItem struct {
	Message messageRef `json:"message"`
}

type historyPage struct {
	History       []historyRecord `json:"history"`
	NextPageToken string          `json:"nextPageToken"`
	HistoryID     string          `json:"historyId"`
}

func (m rawMessage) message() mailbox.Message {
	message := mailbox.Message{
		ID:            m.ID,
		Thread:        m.ThreadID,
		From:          m.headerValue(mimetext.HeaderFrom),
		Sender:        m.headerValue(mimetext.HeaderSender),
		ReplyTo:       m.headerValue(mimetext.HeaderReplyTo),
		To:            m.headerValue(mimetext.HeaderTo),
		Cc:            m.headerValue(mimetext.HeaderCc),
		Bcc:           m.headerValue(mimetext.HeaderBcc),
		Subject:       m.headerValue(mimetext.HeaderSubject),
		MessageID:     m.headerValue(mimetext.HeaderMessageID),
		InReplyTo:     m.headerValue(mimetext.HeaderInReplyTo),
		References:    m.headerValue(mimetext.HeaderReferences),
		AutoSubmitted: m.headerValue(mimetext.HeaderAutoSubmitted),
		ContentType:   m.Payload.MimeType,
		Date:          m.date(),
		Snippet:       m.Snippet,
		Body:          bodyOf(m.Payload),
		Attachments:   attachmentsOf(m.Payload, nil),
	}
	return mailbox.WithLabels(message, m.LabelIDs)
}

func (m rawMessage) headerValue(name string) string {
	var values []string
	for _, item := range m.Payload.Headers {
		if strings.EqualFold(item.Name, name) {
			values = append(values, item.Value)
		}
	}
	return strings.Join(values, ", ")
}

func (m rawMessage) addresses() []string {
	return []string{
		m.headerValue(mimetext.HeaderFrom), m.headerValue(mimetext.HeaderSender), m.headerValue(mimetext.HeaderReplyTo),
		m.headerValue(mimetext.HeaderTo), m.headerValue(mimetext.HeaderCc), m.headerValue(mimetext.HeaderBcc),
	}
}

func (m rawMessage) date() time.Time {
	millis, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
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
	for index := range part.Parts {
		if text := firstPart(part.Parts[index], mimeType); text != "" {
			return text
		}
	}
	return ""
}

func attachmentsOf(part messagePart, found []mailbox.Attachment) []mailbox.Attachment {
	if part.Filename != "" {
		found = append(found, mailbox.Attachment{Part: part.PartID, Name: part.Filename, Type: part.MimeType, Size: part.Body.Size})
	}
	for index := range part.Parts {
		found = attachmentsOf(part.Parts[index], found)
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
