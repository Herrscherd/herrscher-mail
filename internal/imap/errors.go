package imap

import "errors"

var (
	ErrMalformed   = errors.New("the IMAP server sent a reply that is not IMAP")
	ErrOversized   = errors.New("the IMAP server sent more than a reply may hold")
	ErrRefused     = errors.New("the IMAP server refused a command")
	ErrLogin       = errors.New("the IMAP server refused the login")
	ErrNoSTARTTLS  = errors.New("the IMAP server does not offer STARTTLS, so the login is not sent")
	ErrPlaintext   = errors.New("the IMAP server sent data before the TLS handshake, which refuses the connection")
	ErrNonASCII    = errors.New("the IMAP user and password must be ASCII to be sent")
	ErrCredential  = errors.New("the IMAP user or password holds a line break or a NUL, which is never sent")
	ErrPinMismatch = errors.New("the certificate does not match the pinned fingerprint")
)

var protocolErrors = []error{ErrMalformed, ErrOversized, ErrRefused, ErrLogin, ErrNoSTARTTLS, ErrPlaintext, ErrNonASCII, ErrCredential}

type NetworkError struct {
	Cause error
}

func (e *NetworkError) Error() string {
	return e.Cause.Error()
}

func (e *NetworkError) Unwrap() error {
	return e.Cause
}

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

func networkError(err error) error {
	var network *NetworkError
	var certificate *CertificateError
	if err == nil || errors.As(err, &network) || errors.As(err, &certificate) || isProtocolError(err) {
		return err
	}
	return &NetworkError{Cause: err}
}

func isProtocolError(err error) bool {
	for _, protocol := range protocolErrors {
		if errors.Is(err, protocol) {
			return true
		}
	}
	return false
}
