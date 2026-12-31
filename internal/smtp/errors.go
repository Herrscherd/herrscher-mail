package smtp

import "strconv"

type protocolError struct {
	text string
}

func (e *protocolError) Error() string {
	return e.text
}

// Errors of the protocol, to compare with errors.Is.
var (
	ErrMalformed     error = &protocolError{text: "the SMTP server sent a reply that is not SMTP"}
	ErrOversized     error = &protocolError{text: "the SMTP server sent more than a reply may hold"}
	ErrNoSTARTTLS    error = &protocolError{text: "the SMTP server does not offer STARTTLS, so nothing is sent"}
	ErrPlaintext     error = &protocolError{text: "the SMTP server sent data before the TLS handshake, which refuses the connection"}
	ErrNoAuth        error = &protocolError{text: "the SMTP server does not offer AUTH PLAIN, so the password is not sent"}
	ErrLogin         error = &protocolError{text: "the SMTP server refused the login"}
	ErrAuthTemporary error = &protocolError{text: "the SMTP server cannot check the login now: the message is not sent"}
	ErrNonASCII      error = &protocolError{text: "the SMTP user and password must be ASCII to be sent"}
	ErrCredential    error = &protocolError{text: "the SMTP user or password holds a line break or a NUL, which is never sent"}
	ErrLineBreak     error = &protocolError{text: "an SMTP command holds a line break or a NUL, which is never sent"}
	ErrAddress       error = &protocolError{text: "an SMTP address holds a space, a bracket or a non-ASCII byte, which is never sent"}
	ErrTooLarge      error = &protocolError{text: "the message is heavier than the SMTP limit, so it is not sent"}
)

// RefusedError reports a reply that refuses the message at a stage, with its code and never the words of the server.
type RefusedError struct {
	Code  int
	Stage string
}

func (e *RefusedError) Error() string {
	return "the SMTP server refused the message at " + e.Stage + " with code " + strconv.Itoa(e.Code)
}

// NetworkError reports a connection that could not be opened, or was lost before the message was complete.
type NetworkError struct {
	Cause error
}

func (e *NetworkError) Error() string {
	return e.Cause.Error()
}

func (e *NetworkError) Unwrap() error {
	return e.Cause
}

// UncertainError reports a message whose end was sent and whose answer was lost or unreadable: its departure is unknown.
type UncertainError struct {
	Cause error
}

func (e *UncertainError) Error() string {
	return e.Cause.Error()
}

func (e *UncertainError) Unwrap() error {
	return e.Cause
}
