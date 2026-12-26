package mailbox

import "time"

// DepartDelay is how long a message waits in the outbox before it leaves, the window in which it can still be cancelled.
const DepartDelay = 10 * time.Second

const (
	lateAfter         = time.Hour
	sentKeepFor       = 24 * time.Hour
	maxListedOutgoing = 200
)

// OutgoingState is where a waiting message stands in its departure.
type OutgoingState string

// The states of a waiting message, and the state a listing gives to a file it cannot read.
const (
	OutgoingQueued     OutgoingState = "queued"
	OutgoingSending    OutgoingState = "sending"
	OutgoingSent       OutgoingState = "sent"
	OutgoingUncertain  OutgoingState = "uncertain"
	OutgoingBlocked    OutgoingState = "blocked"
	OutgoingReturning  OutgoingState = "returning"
	OutgoingUnreadable OutgoingState = "unreadable"
)

// OutgoingStep is what the outbox does next with a waiting message.
type OutgoingStep int

// The steps of a waiting message: wait, depart, block, return to the draft because it is late, settle an interrupted send, finish a return, or tidy a sent one.
const (
	StepWait OutgoingStep = iota
	StepDepart
	StepBlock
	StepReturnLate
	StepSettleStale
	StepFinishReturn
	StepTidy
)

// Outgoing is a message waiting in the outbox, with the draft it was made from.
type Outgoing struct {
	ID        string        `json:"id"`
	State     OutgoingState `json:"state"`
	Departs   time.Time     `json:"departs"`
	MessageID string        `json:"message_id"`
	Draft     Draft         `json:"draft"`
	Updated   time.Time     `json:"updated"`
	Notice    *Notice       `json:"notice,omitempty"`
}

// OutgoingEntry is a waiting message as the listing shows it.
type OutgoingEntry struct {
	ID         string        `json:"id"`
	State      OutgoingState `json:"state"`
	Departs    time.Time     `json:"departs,omitzero"`
	Subject    string        `json:"subject,omitempty"`
	Recipients string        `json:"recipients,omitempty"`
}

// OutgoingListing is the outbox as the listing gives it, truncated when it is long.
type OutgoingListing struct {
	Entries   []OutgoingEntry `json:"entries"`
	Total     int             `json:"total"`
	Truncated bool            `json:"truncated"`
}

// Queue returns a message waiting to depart at departs, made from the draft as it stands at now.
func Queue(identifier, messageID string, draft Draft, departs, now time.Time) Outgoing {
	return Outgoing{ID: identifier, State: OutgoingQueued, Departs: departs, MessageID: messageID, Draft: draft, Updated: now.UTC()}
}

// Next says what the outbox does with the message at now, without looking at exclusions or retries.
func (o Outgoing) Next(now time.Time) OutgoingStep {
	switch o.State {
	case OutgoingQueued:
		if now.Before(o.Departs) {
			return StepWait
		}
		return StepDepart
	case OutgoingSending:
		return StepSettleStale
	case OutgoingReturning:
		return StepFinishReturn
	case OutgoingSent:
		return StepTidy
	case OutgoingUncertain, OutgoingBlocked, OutgoingUnreadable:
		return StepWait
	}
	return StepWait
}

// DepartureStep says whether a queued message at now is blocked, returned because late, held by a retry, or sent, given its exclusion and retry state.
func (o Outgoing) DepartureStep(now time.Time, excluded, retryWaits bool) OutgoingStep {
	switch {
	case o.State != OutgoingQueued || now.Before(o.Departs):
		return StepWait
	case excluded:
		return StepBlock
	case now.Sub(o.Departs) > lateAfter:
		return StepReturnLate
	case retryWaits:
		return StepWait
	}
	return StepDepart
}

// Cancellable reports whether the message can still be taken back at now: when it is blocked, or queued before its departure.
func (o Outgoing) Cancellable(now time.Time) bool {
	return o.State == OutgoingBlocked || (o.State == OutgoingQueued && now.Before(o.Departs))
}

// Resolvable reports whether the operator can settle the message, which is only possible when its send outcome is unknown.
func (o Outgoing) Resolvable() bool {
	return o.State == OutgoingUncertain
}

// Interrupted reports whether the message was being sent when the send stopped, so that its outcome is unknown.
func (o Outgoing) Interrupted() bool {
	return o.State == OutgoingSending
}

// Expired reports whether a sent message has been kept for long enough at now to be forgotten.
func (o Outgoing) Expired(now time.Time) bool {
	return now.Sub(o.Updated) > sentKeepFor
}

// Claim returns the message as it leaves for the provider at now.
func (o Outgoing) Claim(now time.Time) Outgoing {
	o.State = OutgoingSending
	o.Updated = now.UTC()
	return o
}

// MarkSent returns the message as sent at now, without its draft.
func (o Outgoing) MarkSent(now time.Time) Outgoing {
	o.State = OutgoingSent
	o.Updated = now.UTC()
	o.Draft = Draft{}
	return o
}

// MarkUncertain returns the message whose send outcome is unknown at now.
func (o Outgoing) MarkUncertain(now time.Time) Outgoing {
	o.State = OutgoingUncertain
	o.Updated = now.UTC()
	return o
}

// MarkBlocked returns the message held back by an exclusion at now.
func (o Outgoing) MarkBlocked(now time.Time) Outgoing {
	o.State = OutgoingBlocked
	o.Updated = now.UTC()
	return o
}

// Requeue returns the message put back to wait at now, after a send that the provider refused before storing it.
func (o Outgoing) Requeue(now time.Time) Outgoing {
	o.State = OutgoingQueued
	o.Updated = now.UTC()
	return o
}

// Return returns the message going back to its draft at now, with the notice that explains why.
func (o Outgoing) Return(notice *Notice, now time.Time) Outgoing {
	o.State = OutgoingReturning
	o.Notice = notice
	o.Updated = now.UTC()
	return o
}

// Entry returns the message as the listing shows it: nothing but its identifier and state when excluded, and no subject or recipients when blocked.
func (o Outgoing) Entry(excluded bool, recipients string) OutgoingEntry {
	if excluded {
		return OutgoingEntry{ID: o.ID, State: o.State}
	}
	entry := OutgoingEntry{ID: o.ID, State: o.State, Departs: o.Departs}
	if o.State != OutgoingBlocked {
		entry.Recipients = recipients
		entry.Subject = o.Draft.Subject
	}
	return entry
}

// ListOutgoing returns the listing of the entries, keeping only the first ones when there are too many.
func ListOutgoing(entries []OutgoingEntry) OutgoingListing {
	listing := OutgoingListing{Entries: entries, Total: len(entries)}
	if len(entries) > maxListedOutgoing {
		listing.Entries = entries[:maxListedOutgoing]
		listing.Truncated = true
	}
	return listing
}
