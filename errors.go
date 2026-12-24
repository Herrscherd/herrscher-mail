package mail

import (
	"strconv"
)

type messageError struct {
	text string
	key  string
}

func (e *messageError) Error() string {
	return e.text
}

func (e *messageError) MessageKey() string {
	return e.key
}

func (e *messageError) MessageParams() map[string]any {
	return nil
}

const (
	keySignInExpired     = "mail.error.sign_in_expired"
	keyNoMessage         = "mail.error.no_message"
	keyBadExclusion      = "mail.error.bad_exclusion"
	keyTooLarge          = "mail.error.response_too_large"
	keyRemoteStatus      = "mail.error.remote_status"
	keyNoStateDir        = "mail.error.no_state_dir"
	keySearchParticipant = "mail.error.search_participant"
	keyUnreachable       = "mail.error.unreachable"
	keyUnreadableAnswer  = "mail.error.unreadable_answer"
	keyUnreadableMessage = "mail.error.unreadable_message"
	keyUnknownFolder     = "mail.error.unknown_folder"
	keyNotInFolder       = "mail.error.not_in_folder"
	keyNoIDs             = "mail.error.no_ids"
	keyTooManyIDs        = "mail.error.too_many_ids"
	keyUnknownLabel      = "mail.error.unknown_label"
	keyBadChoice         = "mail.error.bad_choice"
	keyEmptySearch       = "mail.error.empty_search"
	keyBadSnoozeDate     = "mail.error.bad_snooze_date"
	keySnoozeNotFuture   = "mail.error.snooze_not_future"
	keySnoozesUnreadable = "mail.error.snoozes_unreadable"
)

var (
	// ErrSignInExpired reports an account whose access Gmail refused: the operator signs in again.
	ErrSignInExpired = &messageError{text: "the Gmail sign in of this mailbox expired: sign in again", key: keySignInExpired}
	// ErrResponseTooLarge reports a Gmail answer above the size the connector reads.
	ErrResponseTooLarge = &messageError{text: "the answer of Gmail is larger than the connector reads", key: keyTooLarge}
	// ErrNoMessage reports a message the mailbox does not hold, or holds behind an excluded domain.
	ErrNoMessage = &messageError{text: "no such message in this mailbox", key: keyNoMessage}
	// ErrBadExclusion reports an excluded domain that is not a dotted domain name.
	ErrBadExclusion = &messageError{text: "an excluded domain is a dotted domain name, such as bank.example", key: keyBadExclusion}
	// ErrNoStateDir reports a connector given no directory to keep its mail in.
	ErrNoStateDir = &messageError{text: "the mail connector was given no state directory", key: keyNoStateDir}
	// ErrSearchParticipant reports a mail search naming a correspondent that is not an address, or naming none.
	ErrSearchParticipant = &messageError{text: "a mail search names one or more participants, each an email address", key: keySearchParticipant}
	// ErrUnreachable reports a Gmail call that got no answer. It never carries the address, the query or the subject.
	ErrUnreachable      = &messageError{text: "Gmail could not be reached: try again later", key: keyUnreachable}
	errUnreadableAnswer = &messageError{text: "the answer of Gmail is not readable", key: keyUnreadableAnswer}
	// ErrUnknownFolder reports a folder that is neither a system folder nor a label of the mailbox.
	ErrUnknownFolder = &messageError{text: "no such folder in this mailbox", key: keyUnknownFolder}
	// ErrNotInFolder reports a message that is not in the folder the call names.
	ErrNotInFolder = &messageError{text: "the message is not in the folder of the call", key: keyNotInFolder}
	// ErrNoIDs reports a write that names no message.
	ErrNoIDs = &messageError{text: "name at least one message identifier", key: keyNoIDs}
	// ErrTooManyIDs reports a write naming more messages than one call may change.
	ErrTooManyIDs = &messageError{text: "one call changes at most 100 messages", key: keyTooManyIDs}
	// ErrUnknownLabel reports a label the mailbox does not hold.
	ErrUnknownLabel = &messageError{text: "no such label in this mailbox", key: keyUnknownLabel}
	// ErrBadChoice reports a value outside the choices of its parameter.
	ErrBadChoice = &messageError{text: "the value is not one of the choices of the parameter", key: keyBadChoice}
	// ErrEmptySearch reports a search with neither a word nor a filter.
	ErrEmptySearch = &messageError{text: "a search needs a word or a filter", key: keyEmptySearch}
	// ErrBadSnoozeDate reports a snooze date that is not an RFC 3339 instant.
	ErrBadSnoozeDate = &messageError{text: "the snooze date is an RFC 3339 instant, such as 2027-01-15T09:00:00Z", key: keyBadSnoozeDate}
	// ErrSnoozeNotFuture reports a snooze date that is not after now.
	ErrSnoozeNotFuture = &messageError{text: "the snooze date is not in the future", key: keySnoozeNotFuture}
	// ErrSnoozesUnreadable reports a file of waiting messages that cannot be read: it is never replaced by an empty one.
	ErrSnoozesUnreadable = &messageError{text: "the file of snoozed messages cannot be read: it is kept as it is", key: keySnoozesUnreadable}
)

type unreadableStoredMessageError struct {
	id string
}

func (e *unreadableStoredMessageError) Error() string {
	return "the stored copy of message " + e.id + " is unreadable: the next sync fetches it again"
}

func (e *unreadableStoredMessageError) MessageKey() string {
	return keyUnreadableMessage
}

func (e *unreadableStoredMessageError) MessageParams() map[string]any {
	return map[string]any{"ID": e.id}
}

type apiError struct {
	code int
}

func (e *apiError) Error() string {
	return "Gmail answered status " + strconv.Itoa(e.code)
}

func (e *apiError) MessageKey() string {
	return keyRemoteStatus
}

func (e *apiError) MessageParams() map[string]any {
	return map[string]any{"Status": e.code}
}
