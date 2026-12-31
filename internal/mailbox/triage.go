package mailbox

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// AnswerReply is the answer of a message that needs a reply.
const AnswerReply = "reply"

// AnswerNone is the answer of a message that needs no reply.
const AnswerNone = "none"

// Triage is the agent's decision on a received message: whether it needs a reply, and why in one line.
type Triage struct {
	ID         string    `json:"id"`
	Answer     string    `json:"as"`
	Reason     string    `json:"reason,omitempty"`
	Domains    []string  `json:"domains"`
	DomainsCut bool      `json:"domains_cut"`
	Written    time.Time `json:"written"`
}

// About returns the decision with the domains of its message, which an exclusion is checked against once the message is gone.
func (t Triage) About(message Message) Triage {
	t.Domains, t.DomainsCut = message.Domains, message.DomainsCut
	return t
}

// ExcludedBy reports whether an exclusion covers the message of the decision, even one that has left the store.
func (t Triage) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.excludesAny(t.Domains, t.DomainsCut)
}

// OwedReply is a message decided reply that the box has not answered, with the reason of the decision.
type OwedReply struct {
	Message Message
	Reason  string
}

// TriageSet holds at most one decision per message.
type TriageSet []Triage

// NewTriage builds a decision, and reports false when the answer is neither reply nor none, or when the reason is not one line of at most MaxPointBytes.
func NewTriage(identifier, answer, reason string, written time.Time) (Triage, bool) {
	reason = strings.TrimSpace(reason)
	if answer != AnswerReply && answer != AnswerNone || len(reason) > MaxPointBytes || hasControl(reason) {
		return Triage{}, false
	}
	return Triage{ID: identifier, Answer: answer, Reason: reason, Written: written}, true
}

func (o Ownership) answered(thread []Message, received Message) bool {
	return slices.ContainsFunc(thread, func(reply Message) bool {
		return followsIn(reply, received) && o.SentByBox(reply)
	})
}

// Put replaces the decision on the message of the decision, or adds it.
func (s TriageSet) Put(decision Triage) TriageSet {
	kept := s.Keep(func(other Triage) bool { return other.ID != decision.ID })
	return append(kept, decision)
}

// Find returns the decision on a message.
func (s TriageSet) Find(id string) (Triage, bool) {
	index := slices.IndexFunc(s, func(decision Triage) bool { return decision.ID == id })
	if index < 0 {
		return Triage{}, false
	}
	return s[index], true
}

// Keep returns the decisions that keep selects, in their order.
func (s TriageSet) Keep(keep func(Triage) bool) TriageSet {
	return slices.DeleteFunc(slices.Clone(s), func(decision Triage) bool { return !keep(decision) })
}

// Owed returns the messages decided reply that the box has not answered in their thread, the oldest first.
func (s TriageSet) Owed(messages []Message, own Ownership) []OwedReply {
	threads := make(map[string][]Message)
	for index := range messages {
		threads[messages[index].Thread] = append(threads[messages[index].Thread], messages[index])
	}
	visible := VisibleIndex(messages)
	var owed []OwedReply
	for _, decision := range s {
		message, found := visible[decision.ID]
		if found && decision.Answer == AnswerReply && !own.answered(threads[message.Thread], message) {
			owed = append(owed, OwedReply{Message: message, Reason: decision.Reason})
		}
	}
	slices.SortFunc(owed, func(a, b OwedReply) int {
		return cmp.Or(a.Message.Date.Compare(b.Message.Date), strings.Compare(a.Message.ID, b.Message.ID))
	})
	return owed
}
