package mailbox

import (
	"maps"
	"slices"
	"time"
)

// Report is a waiting message and the date it returns to the inbox.
type Report struct {
	ID    string
	Until time.Time
}

// Reports maps each waiting message to the date it returns.
type Reports map[string]time.Time

// ReportAction is what a due report does to its message.
type ReportAction int

// A due report either keeps its message waiting, releases it to the inbox, or is dropped with a message in the trash or spam.
const (
	ReportWait ReportAction = iota
	ReportRelease
	ReportDrop
)

// Holds reports whether a message waits.
func (r Reports) Holds(identifier string) bool {
	_, waiting := r[identifier]
	return waiting
}

// IsDue reports whether a waiting message has reached its date at now.
func (r Reports) IsDue(identifier string, now time.Time) bool {
	until, waiting := r[identifier]
	return waiting && !until.After(now)
}

// Due lists the reports whose date has come at now, earliest first.
func (r Reports) Due(now time.Time) []Report {
	var due []Report
	for identifier, until := range r {
		if !until.After(now) {
			due = append(due, Report{ID: identifier, Until: until})
		}
	}
	slices.SortFunc(due, func(a, b Report) int { return a.Until.Compare(b.Until) })
	return due
}

// Doubtful lists, in identifier order, the waiting messages still ahead of their date that are back in the inbox, whose date may be stale.
func (r Reports) Doubtful(now time.Time, inbox string, stored func(string) (Message, bool)) []string {
	var doubtful []string
	for _, identifier := range slices.Sorted(maps.Keys(r)) {
		message, indexed := stored(identifier)
		if indexed && r[identifier].After(now) && message.HasID(inbox) {
			doubtful = append(doubtful, identifier)
		}
	}
	return doubtful
}

// Forget drops the reports of the given messages and tells whether one of them was waiting.
func (r Reports) Forget(identifiers ...string) bool {
	changed := false
	for _, identifier := range identifiers {
		if r.Holds(identifier) {
			delete(r, identifier)
			changed = true
		}
	}
	return changed
}

// Protected lists the waiting messages, which eviction keeps.
func (r Reports) Protected() Protected {
	protected := make(Protected, len(r))
	for identifier := range r {
		protected.Protect(identifier)
	}
	return protected
}

// DueAction says what a due report does to its message: a message carrying one of the dropped labels loses its report, any other returns to the inbox.
func DueAction(message Message, dropped ...string) ReportAction {
	if message.HasAnyID(dropped...) {
		return ReportDrop
	}
	return ReportRelease
}
