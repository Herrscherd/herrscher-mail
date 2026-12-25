package mail

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxStoredBytes  = 64 << 10
	maxSnippetBytes = 512
	maxFieldBytes   = 1 << 10
	maxAttachments  = 100
	maxDomains      = 500
	maxDomainBytes  = 253
)

var messageIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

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
	RulesClosed   bool         `json:"rules_closed,omitempty"`
	AutoSubmitted string       `json:"auto_submitted,omitempty"`
	ContentType   string       `json:"content_type,omitempty"`
}

func validMessageID(identifier string) bool {
	return messageIdentifier.MatchString(identifier)
}

func (m Message) addresses() []string {
	return []string{m.From, m.Sender, m.ReplyTo, m.To, m.Cc, m.Bcc}
}

func (m Message) hasLabel(names map[string]string, wanted string) bool {
	for _, labelID := range m.LabelIDs {
		if labelID == wanted || names[labelID] == wanted {
			return true
		}
	}
	return false
}

func (m Message) bounded() Message {
	m.Domains, m.DomainsCut = boundedDomains(m.addresses())
	var cut bool
	for _, field := range []*string{&m.From, &m.Sender, &m.ReplyTo, &m.To, &m.Cc, &m.Bcc} {
		*field, cut = clip(*field, maxFieldBytes)
		m.AddressesCut = m.AddressesCut || cut
		m.Truncated = m.Truncated || cut
	}
	for _, field := range []*string{&m.Subject, &m.MessageID, &m.InReplyTo} {
		*field, cut = clip(*field, maxFieldBytes)
		m.Truncated = m.Truncated || cut
	}
	m.References, cut = boundedReferences(m.References)
	m.Truncated = m.Truncated || cut
	m.Snippet, cut = clip(m.Snippet, maxSnippetBytes)
	m.Truncated = m.Truncated || cut
	m.Body, cut = clip(m.Body, maxStoredBytes)
	m.Truncated = m.Truncated || cut
	if len(m.Attachments) > maxAttachments {
		m.Attachments = m.Attachments[:maxAttachments]
		m.Truncated = true
	}
	for index := range m.Attachments {
		m.Attachments[index].Name, cut = clip(m.Attachments[index].Name, maxFieldBytes)
		m.Truncated = m.Truncated || cut
	}
	return m
}

func boundedReferences(text string) (string, bool) {
	if len(text) <= maxFieldBytes {
		return text, false
	}
	identifiers := strings.Fields(text)
	if len(identifiers) == 0 {
		return "", true
	}
	var kept []string
	if fits([]string{identifiers[0]}) {
		kept = []string{identifiers[0]}
	}
	var tail []string
	for index := len(identifiers) - 1; index >= 1; index-- {
		candidate := slices.Concat([]string{identifiers[index]}, tail)
		if !fits(slices.Concat(kept, candidate)) {
			break
		}
		tail = candidate
	}
	return strings.Join(slices.Concat(kept, tail), " "), true
}

func fits(identifiers []string) bool {
	return len(strings.Join(identifiers, " ")) <= maxFieldBytes
}

func boundedDomains(headers []string) ([]string, bool) {
	var domains []string
	for _, header := range headers {
		domains = append(domains, domainsOf(header)...)
	}
	slices.Sort(domains)
	domains = slices.Compact(domains)
	found := len(domains)
	domains = slices.DeleteFunc(domains, func(domain string) bool { return len(domain) > maxDomainBytes })
	domains = domains[:min(len(domains), maxDomains)]
	return slices.Clip(domains), len(domains) < found
}

func (m Message) indexed() Message {
	m.Body = ""
	return m
}

func clip(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}

func newestFirst(messages []Message) {
	slices.SortFunc(messages, func(a, b Message) int {
		return cmp.Or(b.Date.Compare(a.Date), strings.Compare(a.ID, b.ID))
	})
}
