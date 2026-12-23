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
