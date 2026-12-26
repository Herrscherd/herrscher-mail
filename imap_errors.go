package mail

import (
	"errors"
	"fmt"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
)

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
	keyIMAPNetwork     = "mail.error.imap_network"
	keyIMAPListing     = "mail.error.imap_listing"
	keyIMAPFolderName  = "mail.error.imap_folder_name"
	keyIMAPNonASCII    = "mail.error.imap_non_ascii"
	keyIMAPAddress     = "mail.error.imap_address"
	keyIMAPAliases     = "mail.error.imap_aliases"
	keyIMAPSearch      = "mail.error.imap_search"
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
	// ErrIMAPNetwork reports a connection lost, a timeout or an unreachable server, and wraps the cause.
	ErrIMAPNetwork = &messageError{text: "the IMAP server could not be reached or stopped answering", key: keyIMAPNetwork}
	// ErrIMAPListing reports a folder list that is empty or has no INBOX, so nothing is deleted.
	ErrIMAPListing = &messageError{text: "the IMAP server listed no usable folders: nothing was deleted", key: keyIMAPListing}
	// ErrIMAPFolderName reports a folder whose name holds a line break or a NUL, which is skipped.
	ErrIMAPFolderName = &messageError{text: "an IMAP folder name holds a line break or a NUL: the folder is skipped", key: keyIMAPFolderName}
	// ErrIMAPNonASCII reports a user or password that is not ASCII, which the client refuses to send.
	ErrIMAPNonASCII = &messageError{text: "the IMAP user and password must be ASCII: correct the user setting, or create an application password without accented characters", key: keyIMAPNonASCII}
	// ErrIMAPAddress reports an address setting that is not a bare mail address, and the user is not one either.
	ErrIMAPAddress = &messageError{text: "the IMAP setting address must be the mailbox address, bare, such as reader@example.test: the user is used when it is one", key: keyIMAPAddress}
	// ErrIMAPAliases reports an entry of the aliases setting that is not a bare mail address.
	ErrIMAPAliases = &messageError{text: "the IMAP setting aliases must be a comma-separated list of bare mail addresses, such as contact@example.test", key: keyIMAPAliases}
	// ErrIMAPSearch reports an address search, which the IMAP connector does not offer to peers.
	ErrIMAPSearch = &messageError{text: "the address search is not available on an IMAP mailbox", key: keyIMAPSearch}
)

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

func translateIMAPError(err error) error {
	if err == nil {
		return nil
	}
	if certificate, found := errors.AsType[*imap.CertificateError](err); found {
		return &imapCertificateError{seen: certificate.Seen, cause: certificate.Cause}
	}
	if network, found := errors.AsType[*imap.NetworkError](err); found {
		return fmt.Errorf("%w: %w", ErrIMAPNetwork, network.Cause)
	}
	return imapSentinelError(err)
}

func imapSentinelError(err error) error {
	switch {
	case errors.Is(err, imap.ErrMalformed):
		return ErrIMAPMalformed
	case errors.Is(err, imap.ErrOversized):
		return ErrIMAPOversized
	case errors.Is(err, imap.ErrRefused):
		return ErrIMAPRefused
	case errors.Is(err, imap.ErrLogin):
		return ErrIMAPLogin
	case errors.Is(err, imap.ErrNoSTARTTLS):
		return ErrIMAPNoSTARTTLS
	case errors.Is(err, imap.ErrPlaintext):
		return ErrIMAPPlaintext
	case errors.Is(err, imap.ErrNonASCII):
		return ErrIMAPNonASCII
	case errors.Is(err, imap.ErrCredential):
		return ErrIMAPSetting
	}
	return err
}
