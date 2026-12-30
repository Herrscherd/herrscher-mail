package mail

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/smtp"
	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

const attributeSent = `\Sent`

const smtpPermanentFailure = 500

const (
	keySMTPLogin       = "mail.error.smtp_login"
	keySMTPNoSTARTTLS  = "mail.error.smtp_no_starttls"
	keySMTPNoAuth      = "mail.error.smtp_no_auth"
	keySMTPCertificate = "mail.error.smtp_certificate"
	keySentFolder      = "mail.error.sent_folder"
)

// The errors of the SMTP and sent folder paths, each carried with its message key.
var (
	ErrSMTPLogin      = &messageError{text: "the SMTP server refuses the login", key: keySMTPLogin}
	ErrSMTPNoSTARTTLS = &messageError{text: "the SMTP server does not offer STARTTLS: the password is not sent", key: keySMTPNoSTARTTLS}
	ErrSMTPNoAuth     = &messageError{text: "the SMTP server offers no AUTH PLAIN over TLS", key: keySMTPNoAuth}
	ErrSentFolderGone = &messageError{text: "the sent folder is not found on the IMAP server", key: keySentFolder}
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

func translateSMTPError(err error) error {
	if err == nil {
		return nil
	}
	if certificate, found := errors.AsType[*tlsverify.CertificateError](err); found {
		return &smtpCertificateError{seen: certificate.Seen, cause: certificate.Cause}
	}
	switch {
	case errors.Is(err, smtp.ErrLogin):
		return ErrSMTPLogin
	case errors.Is(err, smtp.ErrNoSTARTTLS):
		return ErrSMTPNoSTARTTLS
	case errors.Is(err, smtp.ErrNoAuth):
		return ErrSMTPNoAuth
	}
	return err
}

type smtpCourier struct {
	mailbox *imapProvider
}

func (c smtpCourier) accepts(size int) error {
	if size > smtp.MaxMessageBytes {
		return smtp.ErrTooLarge
	}
	return nil
}

func (c smtpCourier) dial(ctx context.Context) (transport, error) {
	mailbox := c.mailbox
	if !mailbox.sendable() {
		return nil, unsent(ErrIMAPReadOnly)
	}
	if mailbox.secrets == nil {
		return nil, unsent(ErrSignInExpired)
	}
	secret, err := mailbox.secrets.Secret(ctx, settingPassword)
	if err != nil {
		return nil, unsent(err)
	}
	client, err := smtp.Dial(ctx, mailbox.settings.smtpConfig())
	if err != nil {
		return nil, unsent(translateSMTPError(err))
	}
	if err := client.Auth(mailbox.settings.user, secret.Reveal()); err != nil {
		client.Close()
		return nil, unsent(translateSMTPError(err))
	}
	return smtpTransport{client: client, mailbox: mailbox}, nil
}

type smtpTransport struct {
	client  *smtp.Client
	mailbox *imapProvider
}

func (t smtpTransport) send(_ context.Context, outgoing outgoingMail) error {
	sender, err := parseSender(outgoing.from)
	if err != nil {
		return errors.Join(errSendRefused, err)
	}
	return classifySMTPSend(t.client.Send(sender, outgoing.recipients, outgoing.raw))
}

func parseSender(from string) (string, error) {
	parsed, err := mail.ParseAddress(from)
	if err != nil {
		return "", err
	}
	return parsed.Address, nil
}

func classifySMTPSend(err error) error {
	if err == nil {
		return nil
	}
	if refused, found := errors.AsType[*smtp.RefusedError](err); found {
		if refused.Code >= smtpPermanentFailure {
			return errors.Join(errSendRefused, err)
		}
		return errors.Join(connector.ErrUnsent, err)
	}
	if _, uncertain := errors.AsType[*smtp.UncertainError](err); uncertain {
		return translateSMTPError(err)
	}
	if errors.Is(err, smtp.ErrAddress) || errors.Is(err, smtp.ErrTooLarge) {
		return errors.Join(errSendRefused, err)
	}
	return errors.Join(connector.ErrUnsent, translateSMTPError(err))
}

func (t smtpTransport) keep(ctx context.Context, messageID string, raw []byte) error {
	link, err := t.mailbox.connect(ctx)
	if err != nil {
		return err
	}
	defer link.close()
	folder, err := link.sentFolder()
	if err != nil {
		return err
	}
	if _, err = link.examine(folder); err != nil {
		return err
	}
	present, err := link.searchMessageID(messageID)
	if err != nil || present {
		return err
	}
	return link.appendTo(folder, raw)
}

func (t smtpTransport) sendAs(context.Context) ([]Alias, error) {
	aliases := []Alias{{Address: t.mailbox.settings.address, Primary: true}}
	for _, address := range t.mailbox.settings.aliases {
		aliases = append(aliases, Alias{Address: address, Verification: verificationAccepted})
	}
	return aliases, nil
}

func (smtpTransport) carriesBcc() bool {
	return false
}

func (t smtpTransport) close() {
	t.client.Close()
}

func (l *imapLink) sentFolder() (string, error) {
	folders, err := l.list()
	if err != nil {
		return "", err
	}
	for _, folder := range folders {
		if hasAttribute(folder, attributeSent) {
			return folder.Name, nil
		}
	}
	return "", ErrSentFolderGone
}

func hasAttribute(folder imap.Folder, attribute string) bool {
	for _, found := range folder.Attrs {
		if strings.EqualFold(found, attribute) {
			return true
		}
	}
	return false
}

func (l *imapLink) searchMessageID(messageID string) (bool, error) {
	present, err := l.client.SearchMessageID(messageID)
	return present, translateIMAPError(err)
}

func (l *imapLink) appendTo(folder string, raw []byte) error {
	return translateIMAPError(l.client.Append(folder, raw))
}
