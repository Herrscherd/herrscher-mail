package mailbox

import (
	"slices"
)

// Bounds of the links: per message, per target in bytes, and in all for the box.
const (
	MaxLinksPerMessage = 20
	MaxLinkTargetBytes = 512
	MaxLinksPerBox     = 2000
)

// Link relates a message to a target outside the mail: its type, the target in its normalized form, and the domains of the message at the time it was set.
type Link struct {
	Message    string   `json:"message"`
	Type       string   `json:"type"`
	Target     string   `json:"target"`
	Domains    []string `json:"domains"`
	DomainsCut bool     `json:"domains_cut"`
}

// LinkSet holds the links of the box, in the order they were set.
type LinkSet []Link

// LinkLimit tells whether a link may be added to a message of the set.
type LinkLimit int

// The limits a link can meet.
const (
	LinkRoom LinkLimit = iota
	LinkMessageFull
	LinkBoxFull
)

// Limit reports the bound a new link to the message would cross, the box bound first.
func (s LinkSet) Limit(message string) LinkLimit {
	if len(s) >= MaxLinksPerBox {
		return LinkBoxFull
	}
	if len(s.Of(message)) >= MaxLinksPerMessage {
		return LinkMessageFull
	}
	return LinkRoom
}

// Of returns the links of a message, in the order they were set.
func (s LinkSet) Of(message string) LinkSet {
	var found LinkSet
	for _, link := range s {
		if link.Message == message {
			found = append(found, link)
		}
	}
	return found
}

// Find returns the index of the link to a target of a message, or -1.
func (s LinkSet) Find(message, kind, target string) int {
	return slices.IndexFunc(s, func(link Link) bool {
		return link.Message == message && link.Type == kind && link.Target == target
	})
}

// Keep returns the links that keep selects, in their order.
func (s LinkSet) Keep(keep func(Link) bool) LinkSet {
	return slices.DeleteFunc(slices.Clone(s), func(link Link) bool { return !keep(link) })
}

// Newest returns the links from the most recently set to the oldest.
func (s LinkSet) Newest() LinkSet {
	newest := slices.Clone(s)
	slices.Reverse(newest)
	return newest
}

// ExcludedBy reports whether an exclusion covers the message of the link, even one that has left the store.
func (l Link) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.excludesAny(l.Domains, l.DomainsCut)
}
