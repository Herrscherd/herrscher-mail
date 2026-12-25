package mail

import "errors"

const (
	keyIMAPInsecure    = "mail.error.imap_insecure"
	keyIMAPSetting     = "mail.error.imap_setting"
	keyIMAPFingerprint = "mail.error.imap_fingerprint"
	keyIMAPCertificate = "mail.error.imap_certificate"
	keyIMAPNoSTARTTLS  = "mail.error.imap_no_starttls"
	keyIMAPPlaintext   = "mail.error.imap_plaintext"
	keyIMAPMalformed   = "mail.error.imap_malformed"
	keyIMAPOversized   = "mail.error.imap_oversized"
	keyIMAPLogin       = "mail.error.imap_login"
	keyIMAPRefused     = "mail.error.imap_refused"
	keyIMAPReadOnly    = "mail.error.imap_read_only"
	keyIMAPState       = "mail.error.imap_state"
)

var (
	// ErrIMAPInsecure reports an IMAP server reached without TLS or STARTTLS.
	ErrIMAPInsecure = &messageError{text: "an IMAP server is reached over TLS or STARTTLS only, never in clear text", key: keyIMAPInsecure}
	// ErrIMAPSetting reports an IMAP setting that is missing or malformed.
	ErrIMAPSetting = &messageError{text: "an IMAP setting is missing or malformed", key: keyIMAPSetting}
	// ErrIMAPFingerprint reports a certificate fingerprint that is not a SHA-256 in hexadecimal.
	ErrIMAPFingerprint = &messageError{text: "the certificate fingerprint is a SHA-256 of 32 bytes in hexadecimal", key: keyIMAPFingerprint}
	// ErrIMAPNoSTARTTLS reports an IMAP server that does not offer STARTTLS, so no login is sent.
	ErrIMAPNoSTARTTLS = &messageError{text: "the IMAP server does not offer STARTTLS: the login is not sent", key: keyIMAPNoSTARTTLS}
	// ErrIMAPPlaintext reports data received before the TLS handshake, which refuses the connection.
	ErrIMAPPlaintext = &messageError{text: "the IMAP server sent data before the TLS handshake: the connection is refused", key: keyIMAPPlaintext}
	// ErrIMAPMalformed reports a reply from the server that is not IMAP.
	ErrIMAPMalformed = &messageError{text: "the IMAP server sent a reply that is not IMAP", key: keyIMAPMalformed}
	// ErrIMAPOversized reports a reply larger than the bounds allow.
	ErrIMAPOversized = &messageError{text: "the IMAP server sent more than a reply may hold", key: keyIMAPOversized}
	// ErrIMAPLogin reports a login the server refused.
	ErrIMAPLogin = &messageError{text: "the IMAP server refused the login: check the user and the application password", key: keyIMAPLogin}
	// ErrIMAPRefused reports a command the server refused.
	ErrIMAPRefused = &messageError{text: "the IMAP server refused a command", key: keyIMAPRefused}
	// ErrIMAPReadOnly reports a write or send attempted on an IMAP account, which is read only.
	ErrIMAPReadOnly = &messageError{text: "this IMAP mailbox is read only: changes and sends are not available yet", key: keyIMAPReadOnly}
	// ErrIMAPState reports a sync state file that cannot be read.
	ErrIMAPState = &messageError{text: "the IMAP sync state is unreadable: remove its file to read the mailbox again", key: keyIMAPState}
)

var errPinMismatch = errors.New("the certificate does not match the pinned fingerprint")

type imapCertificateError struct {
	seen  string
	cause error
}

func (e *imapCertificateError) Error() string {
	return "the certificate of the IMAP server is refused, its SHA-256 is " + e.seen
}

func (e *imapCertificateError) MessageKey() string {
	return keyIMAPCertificate
}

func (e *imapCertificateError) MessageParams() map[string]any {
	return map[string]any{"Seen": e.seen}
}

func (e *imapCertificateError) Unwrap() error {
	return e.cause
}

func certificateRefusal(seen string, cause error) error {
	return &imapCertificateError{seen: seen, cause: cause}
}
