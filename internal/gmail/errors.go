// Package gmail speaks the Gmail HTTP API: it reads, relabels, searches and sends, and knows nothing of the local copy.
package gmail

import (
	"errors"
	"fmt"
)

var (
	// ErrSignInExpired is returned when Gmail no longer accepts the access token.
	ErrSignInExpired = errors.New("the Gmail sign-in expired")
	// ErrUnreachable is returned when no answer came back from Gmail.
	ErrUnreachable = errors.New("gmail is unreachable")
	// ErrResponseTooLarge is returned when an answer is longer than the client reads.
	ErrResponseTooLarge = errors.New("the gmail answer is larger than the reader accepts")
	// ErrUnreadableAnswer is returned when an answer is not the JSON it should be.
	ErrUnreadableAnswer = errors.New("the gmail answer cannot be read")
	// ErrBudgetSpent is returned instead of a request once the budget of the client is spent.
	ErrBudgetSpent = errors.New("the request budget of this pass is spent")
	// ErrSendRefused is returned when a message was refused before Gmail stored it.
	ErrSendRefused = errors.New("gmail refused the message before storing it")
	// ErrSendTooBig is returned when a message is larger than Gmail accepts.
	ErrSendTooBig = errors.New("the message is larger than Gmail accepts")
	// ErrNoPart is returned when a message holds no attachment with the part identifier asked.
	ErrNoPart = errors.New("the message holds no attachment with this part identifier")
)

// StatusError is an answer of Gmail whose status is not a success.
type StatusError struct {
	Code int
}

// Error describes the status.
func (e StatusError) Error() string {
	return fmt.Sprintf("gmail answered with status %d", e.Code)
}

// TooLargeError is a message heavier than Gmail accepts, with its size and the limit in bytes.
type TooLargeError struct {
	Size  int
	Limit int
}

// Error describes the size and the limit.
func (e TooLargeError) Error() string {
	return fmt.Sprintf("the message weighs %d bytes, above the %d bytes Gmail accepts", e.Size, e.Limit)
}

// UncertainError is the failure of a write that Gmail may have applied.
type UncertainError struct {
	Err error
}

// Error describes the failure of the last attempt.
func (e UncertainError) Error() string {
	return e.Err.Error()
}

// Unwrap returns the failure of the last attempt.
func (e UncertainError) Unwrap() error {
	return e.Err
}

// AttachmentTooLargeError is an attachment heavier than the reader accepts, with its size and the limit in bytes.
type AttachmentTooLargeError struct {
	Size  int64
	Limit int64
}

// Error describes the size and the limit.
func (e AttachmentTooLargeError) Error() string {
	return fmt.Sprintf("the attachment weighs %d bytes, above the %d bytes the reader accepts", e.Size, e.Limit)
}
