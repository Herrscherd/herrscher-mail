package mailbox

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxStoredBytes  = 64 << 10
	maxSnippetBytes = 512
	maxDomains      = 500
	maxDomainBytes  = 253
)

// Bounds a provider or a writer applies before it hands a message over.
const (
	MaxFieldBytes  = 1 << 10
	MaxAttachments = 100
)

// Bounded returns the message cut to the stored bounds, marking every cut as truncated.
func (m Message) Bounded() Message {
	m.Domains, m.DomainsCut = boundedDomains(m.Addresses())
	var cut bool
	for _, field := range []*string{&m.From, &m.Sender, &m.ReplyTo, &m.To, &m.Cc, &m.Bcc} {
		*field, cut = clip(*field, MaxFieldBytes)
		m.AddressesCut = m.AddressesCut || cut
		m.Truncated = m.Truncated || cut
	}
	for _, field := range []*string{&m.Subject, &m.MessageID, &m.InReplyTo} {
		*field, cut = clip(*field, MaxFieldBytes)
		m.Truncated = m.Truncated || cut
	}
	m.References, cut = boundedReferences(m.References)
	m.Truncated = m.Truncated || cut
	m.Snippet, cut = clip(m.Snippet, maxSnippetBytes)
	m.Truncated = m.Truncated || cut
	m.Body, cut = clip(m.Body, maxStoredBytes)
	m.Truncated = m.Truncated || cut
	if len(m.Attachments) > MaxAttachments {
		m.Attachments = m.Attachments[:MaxAttachments]
		m.Truncated = true
	}
	for index := range m.Attachments {
		m.Attachments[index].Name, cut = clip(m.Attachments[index].Name, MaxFieldBytes)
		m.Truncated = m.Truncated || cut
	}
	return m
}

func boundedReferences(text string) (string, bool) {
	if len(text) <= MaxFieldBytes {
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
	return len(strings.Join(identifiers, " ")) <= MaxFieldBytes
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

// Snippet returns the words of a text joined by single spaces, cut to the snippet bound.
func Snippet(text string) string {
	snippet, _ := clip(strings.Join(strings.Fields(text), " "), maxSnippetBytes)
	return snippet
}
