package gmail

import (
	"errors"
	"fmt"
)

var (
	ErrSignInExpired    = errors.New("the Gmail sign-in expired")
	ErrUnreachable      = errors.New("gmail is unreachable")
	ErrResponseTooLarge = errors.New("the gmail answer is larger than the reader accepts")
	ErrUnreadableAnswer = errors.New("the gmail answer cannot be read")
	ErrBudgetSpent      = errors.New("the request budget of this pass is spent")
	ErrSendRefused      = errors.New("gmail refused the message before storing it")
	ErrSendTooBig       = errors.New("the message is larger than Gmail accepts")
)

type StatusError struct {
	Code int
}

func (e StatusError) Error() string {
	return fmt.Sprintf("gmail answered with status %d", e.Code)
}

type TooLargeError struct {
	Size  int
	Limit int
}

func (e TooLargeError) Error() string {
	return fmt.Sprintf("the message weighs %d bytes, above the %d bytes Gmail accepts", e.Size, e.Limit)
}

type UncertainError struct {
	Err error
}

func (e UncertainError) Error() string {
	return e.Err.Error()
}

func (e UncertainError) Unwrap() error {
	return e.Err
}
