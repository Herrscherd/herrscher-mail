package mailbox

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
)

var messageIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Labels every provider shares.
const (
	UnreadLabel  = "UNREAD"
	StarredLabel = "STARRED"
	SentLabel    = "SENT"
	DraftLabel   = "DRAFT"
	InboxLabel   = "INBOX"
	TrashLabel   = "TRASH"
	SpamLabel    = "SPAM"
)

// Label is a tag a message can carry, such as an inbox or a user folder.
type Label struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// Attachment describes a file attached to a message: its name, type and size, never its content.
type Attachment struct {
	Part string `json:"part"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// Message is a synced message as the store keeps it, with its headers and a bounded plain text body.
type Message struct {
	ID            string       `json:"id"`
	Thread        string       `json:"thread"`
	From          string       `json:"from"`
	Sender        string       `json:"sender"`
	ReplyTo       string       `json:"reply_to"`
	To            string       `json:"to"`
	Cc            string       `json:"cc"`
	Bcc           string       `json:"bcc"`
	Subject       string       `json:"subject"`
	MessageID     string       `json:"message_id"`
	InReplyTo     string       `json:"in_reply_to"`
	References    string       `json:"references"`
	Date          time.Time    `json:"date"`
	LabelIDs      []string     `json:"label_ids"`
	Unread        bool         `json:"unread"`
	Starred       bool         `json:"starred"`
	Snippet       string       `json:"snippet"`
	Body          string       `json:"body"`
	Truncated     bool         `json:"truncated"`
	Attachments   []Attachment `json:"attachments"`
	Domains       []string     `json:"domains"`
	DomainsCut    bool         `json:"domains_cut"`
	AddressesCut  bool         `json:"addresses_cut"`
	RulesSeen     []string     `json:"rules_seen,omitempty"`
	RulesMatched  []string     `json:"rules_matched,omitempty"`
	RulesLocal    []string     `json:"rules_local,omitempty"`
	RulesStarted  []string     `json:"rules_started,omitempty"`
	RulesClosed   bool         `json:"rules_closed,omitempty"`
	AutoSubmitted string       `json:"auto_submitted,omitempty"`
	ContentType   string       `json:"content_type,omitempty"`
}

// ValidMessageID reports whether an identifier has the shape of a message identifier.
func ValidMessageID(identifier string) bool {
	return messageIdentifier.MatchString(identifier)
}

// Addresses lists the six address headers of the message.
func (m Message) Addresses() []string {
	return []string{m.From, m.Sender, m.ReplyTo, m.To, m.Cc, m.Bcc}
}

// HasLabel reports whether the message carries a label by identifier or by name.
func (m Message) HasLabel(names map[string]string, wanted string) bool {
	for _, labelID := range m.LabelIDs {
		if labelID == wanted || names[labelID] == wanted {
			return true
		}
	}
	return false
}

// HasID reports whether the message carries the label with this identifier.
func (m Message) HasID(labelID string) bool {
	return slices.Contains(m.LabelIDs, labelID)
}

// InTrashOrSpam reports whether the message sits in the trash or in the spam.
func (m Message) InTrashOrSpam() bool {
	return m.HasID(TrashLabel) || m.HasID(SpamLabel)
}

// Indexed returns the message without its body, as the index keeps it.
func (m Message) Indexed() Message {
	m.Body = ""
	return m
}

// WithLabels returns the message carrying these labels, with its read and starred states.
func WithLabels(message Message, labelIDs []string) Message {
	message.LabelIDs = labelIDs
	message.Unread = slices.Contains(labelIDs, UnreadLabel)
	message.Starred = slices.Contains(labelIDs, StarredLabel)
	return message
}

// NewestFirst sorts messages from the most recent to the oldest, ties broken by identifier.
func NewestFirst(messages []Message) {
	slices.SortFunc(messages, func(a, b Message) int {
		return cmp.Or(b.Date.Compare(a.Date), strings.Compare(a.ID, b.ID))
	})
}
