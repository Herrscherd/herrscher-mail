package mailbox

import "errors"

// ErrAbsent reports a message the mailbox does not hold.
var ErrAbsent = errors.New("no such message in this mailbox")

// UnreadableError reports a stored copy of a message that cannot be read.
type UnreadableError struct {
	ID string
}

// Error describes the unreadable stored copy.
func (e *UnreadableError) Error() string {
	return "the stored copy of message " + e.ID + " is unreadable"
}
