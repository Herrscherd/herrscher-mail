package imap

import "errors"

type protocolError struct {
	text string
}

func (e *protocolError) Error() string {
	return e.text
}

// Errors of the protocol, to compare with errors.Is.
var (
	ErrMalformed  error = &protocolError{text: "the IMAP server sent a reply that is not IMAP"}
	ErrOversized  error = &protocolError{text: "the IMAP server sent more than a reply may hold"}
	ErrRefused    error = &protocolError{text: "the IMAP server refused a command"}
	ErrLogin      error = &protocolError{text: "the IMAP server refused the login"}
	ErrNoSTARTTLS error = &protocolError{text: "the IMAP server does not offer STARTTLS, so the login is not sent"}
	ErrPlaintext  error = &protocolError{text: "the IMAP server sent data before the TLS handshake, which refuses the connection"}
	ErrNonASCII   error = &protocolError{text: "the IMAP user and password must be ASCII to be sent"}
	ErrCredential error = &protocolError{text: "the IMAP user or password holds a line break or a NUL, which is never sent"}
	ErrLineBreak  error = &protocolError{text: "an IMAP command holds a line break or a NUL, which is never sent"}
)

var errPinMismatch = errors.New("the certificate does not match the pinned fingerprint")

// NetworkError reports a connection that could not be opened, or was lost.
type NetworkError struct {
	Cause error
}

func (e *NetworkError) Error() string {
	return e.Cause.Error()
}

func (e *NetworkError) Unwrap() error {
	return e.Cause
}

// CertificateError reports a refused server certificate with its SHA-256, so that it can be pinned.
type CertificateError struct {
	Seen  string
	Cause error
}

func (e *CertificateError) Error() string {
	return "the certificate of the IMAP server is refused, its SHA-256 is " + e.Seen
}

func (e *CertificateError) Unwrap() error {
	return e.Cause
}

// UncertainError reports a command that was sent and whose answer was lost or unreadable: its effect is unknown.
type UncertainError struct {
	Cause error
}

func (e *UncertainError) Error() string {
	return e.Cause.Error()
}

func (e *UncertainError) Unwrap() error {
	return e.Cause
}

func networkError(err error) error {
	var protocol *protocolError
	var network *NetworkError
	var certificate *CertificateError
	if err == nil || errors.As(err, &protocol) || errors.As(err, &network) || errors.As(err, &certificate) {
		return err
	}
	return &NetworkError{Cause: err}
}
