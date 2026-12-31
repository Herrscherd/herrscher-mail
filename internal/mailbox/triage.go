package mailbox

import (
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
	ID      string    `json:"id"`
	Answer  string    `json:"as"`
	Reason  string    `json:"reason,omitempty"`
	Written time.Time `json:"written"`
}

// TriageSet holds at most one decision per message.
type TriageSet []Triage

// NewTriage builds a decision, and reports false when the answer is neither reply nor none, or when the reason is not one line of at most MaxPointBytes.
func NewTriage(identifier, answer, reason string, written time.Time) (Triage, bool) {
	reason = strings.TrimSpace(reason)
	if answer != AnswerReply && answer != AnswerNone || len(reason) > MaxPointBytes || strings.ContainsAny(reason, "\r\n") {
		return Triage{}, false
	}
	return Triage{ID: identifier, Answer: answer, Reason: reason, Written: written}, true
}

// AnsweredBy reports whether the box wrote in the thread after a received message: a reply of someone else does not count.
func (o Ownership) AnsweredBy(thread []Message, received Message) bool {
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
