package mailbox

import (
	"cmp"
	"slices"
	"time"
)

// Change is an edit of the labels of messages: the labels it adds and removes, and the snooze it sets or clears.
type Change struct {
	Add         []string
	Remove      []string
	Until       time.Time
	ClearSnooze bool
}

// ArchiveChange takes a message out of the inbox and clears its snooze.
func ArchiveChange(inbox string) Change {
	return Change{Remove: []string{inbox}, ClearSnooze: true}
}

// TrashChange moves a message from the inbox to the trash and clears its snooze.
func TrashChange(inbox, trash string) Change {
	return Change{Add: []string{trash}, Remove: []string{inbox}, ClearSnooze: true}
}

// Apply returns the labels of a message once the change is made.
func (c Change) Apply(labelIDs []string) []string {
	kept := slices.DeleteFunc(slices.Clone(labelIDs), func(labelID string) bool {
		return slices.Contains(c.Remove, labelID)
	})
	for _, labelID := range c.Add {
		if !slices.Contains(kept, labelID) {
			kept = append(kept, labelID)
		}
	}
	return kept
}

// Empty reports a change that touches no label and no snooze.
func (c Change) Empty() bool {
	return len(c.Add) == 0 && len(c.Remove) == 0 && !c.TouchesSnoozes()
}

// TouchesSnoozes reports a change that sets or clears a snooze.
func (c Change) TouchesSnoozes() bool {
	return !c.Until.IsZero() || c.ClearSnooze
}

// IDs lists the labels the change adds or removes.
func (c Change) IDs() []string {
	return slices.Concat(c.Add, c.Remove)
}

// Excluding drops the given labels from the change.
func (c Change) Excluding(identifiers []string) Change {
	return Change{
		Add:         slices.DeleteFunc(slices.Clone(c.Add), func(id string) bool { return slices.Contains(identifiers, id) }),
		Remove:      slices.DeleteFunc(slices.Clone(c.Remove), func(id string) bool { return slices.Contains(identifiers, id) }),
		Until:       c.Until,
		ClearSnooze: c.ClearSnooze,
	}
}

// With merges next into the change, next winning on a label both name.
func (c Change) With(next Change) Change {
	return Change{
		Add:         UnionIDs(withoutIDs(c.Add, next.Remove), next.Add),
		Remove:      UnionIDs(withoutIDs(c.Remove, next.Add), next.Remove),
		Until:       cmp.Or(next.Until, c.Until),
		ClearSnooze: c.ClearSnooze || next.ClearSnooze,
	}
}

// SameEdit reports two changes that add and remove the same labels and clear snoozes alike.
func (c Change) SameEdit(other Change) bool {
	return slices.Equal(c.Add, other.Add) && slices.Equal(c.Remove, other.Remove) && c.ClearSnooze == other.ClearSnooze
}

// UnionIDs appends the identifiers of more that identifiers does not hold yet.
func UnionIDs(identifiers, more []string) []string {
	kept := slices.Clone(identifiers)
	for _, identifier := range more {
		if !slices.Contains(kept, identifier) {
			kept = append(kept, identifier)
		}
	}
	return kept
}

func withoutIDs(identifiers, dropped []string) []string {
	return slices.DeleteFunc(slices.Clone(identifiers), func(id string) bool { return slices.Contains(dropped, id) })
}
