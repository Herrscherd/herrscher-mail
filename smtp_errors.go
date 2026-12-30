package mail

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Herrscherd/herrscher-mail/internal/smtp"
	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

const (
	keySMTPInsecure       = "mail.error.smtp_insecure"
	keySMTPSetting        = "mail.error.smtp_setting"
	keySMTPFingerprint    = "mail.error.smtp_fingerprint"
	keySMTPNoHost         = "mail.error.smtp_no_host"
	keySMTPLogin          = "mail.error.smtp_login"
	keySMTPAuthTemporary  = "mail.error.smtp_auth_temporary"
	keySMTPNoSTARTTLS     = "mail.error.smtp_no_starttls"
	keySMTPNoAuth         = "mail.error.smtp_no_auth"
	keySMTPCertificate    = "mail.error.smtp_certificate"
	keySMTPRefused        = "mail.error.smtp_refused"
	keySMTPNetwork        = "mail.error.smtp_network"
	keySMTPPlaintext      = "mail.error.smtp_plaintext"
	keySMTPMalformed      = "mail.error.smtp_malformed"
	keySMTPOversized      = "mail.error.smtp_oversized"
	keySMTPNonASCII       = "mail.error.smtp_non_ascii"
	keySMTPAccountInvalid = "mail.error.smtp_credential"
	keySMTPLineBreak      = "mail.error.smtp_line_break"
	keySMTPAddress        = "mail.error.smtp_address"
	keySMTPTooLarge       = "mail.error.smtp_too_large"
	keySentFolder         = "mail.error.sent_folder"
)

// The errors of the SMTP settings, of the SMTP paths and of the sent folder, each carried with its message key.
var (
	ErrSMTPInsecure      = &messageError{text: "the SMTP server is reached over TLS or STARTTLS only, never in clear text", key: keySMTPInsecure}
	ErrSMTPSetting       = &messageError{text: "an SMTP setting is missing or malformed", key: keySMTPSetting}
	ErrSMTPFingerprint   = &messageError{text: "the SMTP certificate fingerprint is a SHA-256 of 32 bytes in hexadecimal", key: keySMTPFingerprint}
	ErrSMTPNoHost        = &messageError{text: "the SMTP settings smtp_port, smtp_security and smtp_fingerprint need smtp_host: sending stays disabled", key: keySMTPNoHost}
	ErrSMTPLogin         = &messageError{text: "the SMTP server refused the login: check the user and the application password", key: keySMTPLogin}
	ErrSMTPAuthTemporary = &messageError{text: "the SMTP server cannot check the login now: the message is not sent and is tried again", key: keySMTPAuthTemporary}
	ErrSMTPNoSTARTTLS    = &messageError{text: "the SMTP server does not offer STARTTLS: the password is not sent", key: keySMTPNoSTARTTLS}
	ErrSMTPNoAuth        = &messageError{text: "the SMTP server offers no AUTH PLAIN over TLS", key: keySMTPNoAuth}
	ErrSMTPNetwork       = &messageError{text: "the SMTP server could not be reached or stopped answering", key: keySMTPNetwork}
	ErrSMTPPlaintext     = &messageError{text: "the SMTP server sent data before the TLS handshake: the connection is refused", key: keySMTPPlaintext}
	ErrSMTPMalformed     = &messageError{text: "the SMTP server sent a reply that is not SMTP", key: keySMTPMalformed}
	ErrSMTPOversized     = &messageError{text: "the SMTP server sent more than a reply may hold", key: keySMTPOversized}
	ErrSMTPNonASCII      = &messageError{text: "the SMTP user and password must be ASCII to be sent: correct the setting, or create an application password without accented characters", key: keySMTPNonASCII}
	ErrSMTPCredential    = &messageError{text: "the SMTP user or password holds a line break or a NUL: it is never sent", key: keySMTPAccountInvalid}
	ErrSMTPLineBreak     = &messageError{text: "an SMTP command holds a line break or a NUL: it is never sent", key: keySMTPLineBreak}
	ErrSMTPAddress       = &messageError{text: "an address holds a space, a bracket or a non-ASCII byte: the message is not sent", key: keySMTPAddress}
	ErrSMTPTooLarge      = &messageError{text: "the message is heavier than the SMTP limit: the message is not sent", key: keySMTPTooLarge}
	ErrSentFolderGone    = &messageError{text: "the sent folder is not found on the IMAP server", key: keySentFolder}
)

type smtpCertificateError struct {
	seen  string
	cause error
}

func (e *smtpCertificateError) Error() string {
	return "the certificate of the SMTP server is refused, its SHA-256 is " + e.seen
}

func (e *smtpCertificateError) MessageKey() string {
	return keySMTPCertificate
}

func (e *smtpCertificateError) MessageParams() map[string]any {
	return map[string]any{"Seen": e.seen}
}

func (e *smtpCertificateError) Unwrap() error {
	return e.cause
}

type smtpRefusedError struct {
	code  int
	stage string
	cause error
}

func (e *smtpRefusedError) Error() string {
	return "the SMTP server refused the message at " + e.stage + " with code " + strconv.Itoa(e.code)
}

func (e *smtpRefusedError) MessageKey() string {
	return keySMTPRefused
}

func (e *smtpRefusedError) MessageParams() map[string]any {
	return map[string]any{"Code": e.code, "Stage": e.stage}
}

func (e *smtpRefusedError) Unwrap() error {
	return e.cause
}

func translateSMTPError(err error) error {
	if err == nil {
		return nil
	}
	if uncertain, found := errors.AsType[*smtp.UncertainError](err); found {
		return &smtp.UncertainError{Cause: translateSMTPError(uncertain.Cause)}
	}
	if certificate, found := errors.AsType[*tlsverify.CertificateError](err); found {
		return &smtpCertificateError{seen: certificate.Seen, cause: certificate.Cause}
	}
	if refused, found := errors.AsType[*smtp.RefusedError](err); found {
		return &smtpRefusedError{code: refused.Code, stage: refused.Stage, cause: err}
	}
	if network, found := errors.AsType[*smtp.NetworkError](err); found {
		return fmt.Errorf("%w: %w", ErrSMTPNetwork, network.Cause)
	}
	return smtpSentinelError(err)
}

func smtpSentinelError(err error) error {
	switch {
	case errors.Is(err, smtp.ErrLogin):
		return ErrSMTPLogin
	case errors.Is(err, smtp.ErrAuthTemporary):
		return ErrSMTPAuthTemporary
	case errors.Is(err, smtp.ErrNoSTARTTLS):
		return ErrSMTPNoSTARTTLS
	case errors.Is(err, smtp.ErrNoAuth):
		return ErrSMTPNoAuth
	case errors.Is(err, smtp.ErrPlaintext):
		return ErrSMTPPlaintext
	case errors.Is(err, smtp.ErrMalformed):
		return ErrSMTPMalformed
	case errors.Is(err, smtp.ErrOversized):
		return ErrSMTPOversized
	case errors.Is(err, smtp.ErrNonASCII):
		return ErrSMTPNonASCII
	case errors.Is(err, smtp.ErrCredential):
		return ErrSMTPCredential
	case errors.Is(err, smtp.ErrLineBreak):
		return ErrSMTPLineBreak
	case errors.Is(err, smtp.ErrAddress):
		return ErrSMTPAddress
	case errors.Is(err, smtp.ErrTooLarge):
		return ErrSMTPTooLarge
	}
	return err
}
