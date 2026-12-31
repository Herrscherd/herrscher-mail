package mail

import (
	"errors"
	"fmt"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

const (
	keyIMAPInsecure        = "mail.error.imap_insecure"
	keyIMAPSetting         = "mail.error.imap_setting"
	keyIMAPFingerprint     = "mail.error.imap_fingerprint"
	keyIMAPCertificate     = "mail.error.imap_certificate"
	keyIMAPNoSTARTTLS      = "mail.error.imap_no_starttls"
	keyIMAPPlaintext       = "mail.error.imap_plaintext"
	keyIMAPMalformed       = "mail.error.imap_malformed"
	keyIMAPOversized       = "mail.error.imap_oversized"
	keyIMAPLogin           = "mail.error.imap_login"
	keyIMAPRefused         = "mail.error.imap_refused"
	keyIMAPReadOnly        = "mail.error.imap_read_only"
	keyIMAPState           = "mail.error.imap_state"
	keyIMAPNetwork         = "mail.error.imap_network"
	keyIMAPListing         = "mail.error.imap_listing"
	keyIMAPFolderName      = "mail.error.imap_folder_name"
	keyIMAPNonASCII        = "mail.error.imap_non_ascii"
	keyIMAPAddress         = "mail.error.imap_address"
	keyIMAPAliases         = "mail.error.imap_aliases"
	keyIMAPSearch          = "mail.error.imap_search"
	keyIMAPNoLabel         = "mail.error.imap_no_label"
	keyIMAPNoSnooze        = "mail.error.imap_no_snooze"
	keyIMAPNoMove          = "mail.error.imap_no_move"
	keyIMAPFlagNotKept     = "mail.error.imap_flag_not_kept"
	keyIMAPFolderReadOnly  = "mail.error.imap_folder_read_only"
	keyIMAPValidity        = "mail.error.imap_validity"
	keyIMAPMissingFolder   = "mail.error.imap_missing_folder"
	keyIMAPMoves           = "mail.error.imap_moves"
	keyIMAPKeyword         = "mail.error.imap_keyword"
	keyIMAPSnoozeUntracked = "mail.error.imap_snooze_untracked"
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
	// ErrIMAPReadOnly reports a send asked on an IMAP mailbox without the SMTP settings.
	ErrIMAPReadOnly = &messageError{text: "an IMAP mailbox sends only with the SMTP settings: nothing was sent", key: keyIMAPReadOnly}
	// ErrIMAPNoLabel reports a label that an IMAP mailbox cannot store, so nothing is changed.
	ErrIMAPNoLabel = &messageError{text: "this label cannot be stored on an IMAP mailbox: only read, starred, the moves to the inbox, the archive, the trash or the spam, and the keywords are written", key: keyIMAPNoLabel}
	// ErrIMAPNoSnooze reports a snooze asked on a server without UIDPLUS, which would lose the return date, so nothing is changed.
	ErrIMAPNoSnooze = &messageError{text: "snoozes need the UIDPLUS extension on the IMAP server: nothing was changed", key: keyIMAPNoSnooze}
	// ErrIMAPKeyword reports a keyword that is not an IMAP atom, so nothing is sent.
	ErrIMAPKeyword = &messageError{text: "this keyword is not an IMAP atom: nothing was changed", key: keyIMAPKeyword}
	// ErrIMAPSnoozeUntracked reports a snooze whose message the server moved without reporting its new place, so its return date is lost.
	ErrIMAPSnoozeUntracked = &messageError{text: "the IMAP server moved the message without reporting its new place: its return date is lost, check the archive folder", key: keyIMAPSnoozeUntracked}
	// ErrIMAPNoMove reports a server that offers neither MOVE nor UIDPLUS, so no message can leave its folder.
	ErrIMAPNoMove = &messageError{text: "the IMAP server offers neither MOVE nor UIDPLUS: nothing was changed", key: keyIMAPNoMove}
	// ErrIMAPFlagNotKept reports a folder that does not store a flag the change needs, so nothing is changed.
	ErrIMAPFlagNotKept = &messageError{text: "the IMAP folder does not store the flag this change needs: nothing was changed", key: keyIMAPFlagNotKept}
	// ErrIMAPFolderReadOnly reports a folder the server opens read only, so nothing is changed.
	ErrIMAPFolderReadOnly = &messageError{text: "the IMAP server opens this folder read only: nothing was changed", key: keyIMAPFolderReadOnly}
	// ErrIMAPValidity reports a folder whose UIDVALIDITY changed since the last sync, so nothing is changed.
	ErrIMAPValidity = &messageError{text: "the IMAP folder changed since the last sync: nothing was changed, the mailbox is read again", key: keyIMAPValidity}
	// ErrIMAPState reports a sync state file that cannot be read.
	ErrIMAPState = &messageError{text: "the IMAP sync state is unreadable: remove its file to read the mailbox again", key: keyIMAPState}
	// ErrIMAPMoves reports a moves journal that cannot be read, so no move is written or applied.
	ErrIMAPMoves = &messageError{text: "the IMAP moves journal is unreadable: nothing was changed", key: keyIMAPMoves}
	// ErrIMAPNetwork reports a connection lost, a timeout or an unreachable server, and wraps the cause.
	ErrIMAPNetwork = &messageError{text: "the IMAP server could not be reached or stopped answering", key: keyIMAPNetwork}
	// ErrIMAPListing reports a folder list that is empty or has no INBOX, so nothing is deleted.
	ErrIMAPListing = &messageError{text: "the IMAP server listed no usable folders: nothing was deleted", key: keyIMAPListing}
	// ErrIMAPFolderName reports a folder whose name holds a line break or a NUL, which is not used.
	ErrIMAPFolderName = &messageError{text: "an IMAP folder name holds a line break or a NUL: the folder is not used", key: keyIMAPFolderName}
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

type writerOpenError struct {
	err error
}

func (e *writerOpenError) Error() string {
	return e.err.Error()
}

func (e *writerOpenError) Unwrap() error {
	return e.err
}

type untrackedSnoozeError struct {
	identities []string
}

func (e *untrackedSnoozeError) Error() string {
	return ErrIMAPSnoozeUntracked.Error()
}

func (e *untrackedSnoozeError) MessageKey() string {
	return keyIMAPSnoozeUntracked
}

func (e *untrackedSnoozeError) MessageParams() map[string]any {
	return nil
}

func (e *untrackedSnoozeError) Unwrap() error {
	return ErrIMAPSnoozeUntracked
}

func isIMAPOutage(err error) bool {
	if errors.Is(err, ErrIMAPNetwork) || errors.Is(err, ErrIMAPLogin) {
		return true
	}
	_, certificate := errors.AsType[*imapCertificateError](err)
	_, opened := errors.AsType[*writerOpenError](err)
	return certificate || opened
}

type imapMissingFolderError struct {
	attr string
}

func (e *imapMissingFolderError) Error() string {
	return "the IMAP server has no folder marked " + e.attr + ": nothing was changed"
}

func (e *imapMissingFolderError) MessageKey() string {
	return keyIMAPMissingFolder
}

func (e *imapMissingFolderError) MessageParams() map[string]any {
	return map[string]any{"Attr": e.attr}
}

func translateIMAPError(err error) error {
	if err == nil {
		return nil
	}
	if uncertain, found := errors.AsType[*imap.UncertainError](err); found {
		return translateIMAPError(uncertain.Cause)
	}
	if certificate, found := errors.AsType[*tlsverify.CertificateError](err); found {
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
	case errors.Is(err, imap.ErrLineBreak):
		return ErrIMAPFolderName
	}
	return err
}
