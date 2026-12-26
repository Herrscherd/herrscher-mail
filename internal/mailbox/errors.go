package mailbox

const (
	keyNoMessage         = "mail.error.no_message"
	keyUnreadableMessage = "mail.error.unreadable_message"
)

// ErrAbsent reports a message the mailbox does not hold, or holds behind an excluded domain.
var ErrAbsent error = &keyedError{text: "no such message in this mailbox", key: keyNoMessage}

type keyedError struct {
	text string
	key  string
}

func (e *keyedError) Error() string {
	return e.text
}

func (e *keyedError) MessageKey() string {
	return e.key
}

func (e *keyedError) MessageParams() map[string]any {
	return nil
}

// UnreadableError reports a stored copy of a message that cannot be read: the next sync fetches it again.
type UnreadableError struct {
	ID string
}

// Error describes the unreadable stored copy.
func (e *UnreadableError) Error() string {
	return "the stored copy of message " + e.ID + " is unreadable: the next sync fetches it again"
}

// MessageKey returns the translation key of the report.
func (e *UnreadableError) MessageKey() string {
	return keyUnreadableMessage
}

// MessageParams returns the values the report is rendered with.
func (e *UnreadableError) MessageParams() map[string]any {
	return map[string]any{"ID": e.ID}
}
