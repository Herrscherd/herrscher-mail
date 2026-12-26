package mailbox

import (
	"maps"
	"slices"
	"time"
)

// Snooze is a waiting message and the date it returns to the inbox.
type Snooze struct {
	ID    string
	Until time.Time
}

// Snoozes maps each waiting message to the date it returns.
type Snoozes map[string]time.Time

// SnoozeAction is what a due snooze does to its message.
type SnoozeAction int

// A due snooze either keeps its message waiting, releases it to the inbox, or is dropped with a message in the trash or spam.
const (
	SnoozeWait SnoozeAction = iota
	SnoozeRelease
	SnoozeDrop
)

// Holds reports whether a message waits.
func (s Snoozes) Holds(identifier string) bool {
	_, waiting := s[identifier]
	return waiting
}

// IsDue reports whether a waiting message has reached its date at now.
func (s Snoozes) IsDue(identifier string, now time.Time) bool {
	until, waiting := s[identifier]
	return waiting && hasCome(until, now)
}

func hasCome(until, now time.Time) bool {
	return !until.After(now)
}

// Due lists the snoozes whose date has come at now, earliest first.
func (s Snoozes) Due(now time.Time) []Snooze {
	var due []Snooze
	for identifier, until := range s {
		if hasCome(until, now) {
			due = append(due, Snooze{ID: identifier, Until: until})
		}
	}
	slices.SortFunc(due, func(a, b Snooze) int { return a.Until.Compare(b.Until) })
	return due
}

// Doubtful lists, in identifier order, the waiting messages still ahead of their date that are back in the inbox, whose date may be stale.
func (s Snoozes) Doubtful(now time.Time, inbox string, stored func(string) (Message, bool)) []string {
	var doubtful []string
	for _, identifier := range slices.Sorted(maps.Keys(s)) {
		message, indexed := stored(identifier)
		if indexed && !hasCome(s[identifier], now) && message.HasID(inbox) {
			doubtful = append(doubtful, identifier)
		}
	}
	return doubtful
}

// Forget drops the snoozes of the given messages and tells whether one of them was waiting.
func (s Snoozes) Forget(identifiers ...string) bool {
	changed := false
	for _, identifier := range identifiers {
		if s.Holds(identifier) {
			delete(s, identifier)
			changed = true
		}
	}
	return changed
}

// Protected lists the waiting messages, which eviction keeps.
func (s Snoozes) Protected() Protected {
	protected := make(Protected, len(s))
	for identifier := range s {
		protected.Protect(identifier)
	}
	return protected
}

// DueAction says what a due snooze does to its message: a message carrying one of the dropped labels loses its snooze, any other returns to the inbox.
func DueAction(message Message, dropped ...string) SnoozeAction {
	if message.HasAnyID(dropped...) {
		return SnoozeDrop
	}
	return SnoozeRelease
}
