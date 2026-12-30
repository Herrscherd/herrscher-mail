package mail

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/smtp"
)

const attributeSent = `\Sent`

const smtpPermanentFailure = 500

type smtpCourier struct {
	mailbox *imapProvider
}

func (c smtpCourier) accepts(size int) error {
	if size > smtp.MaxMessageBytes {
		return ErrSMTPTooLarge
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
			return errors.Join(errSendRefused, translateSMTPError(err))
		}
		return errors.Join(connector.ErrUnsent, translateSMTPError(err))
	}
	if _, uncertain := errors.AsType[*smtp.UncertainError](err); uncertain {
		return translateSMTPError(err)
	}
	if errors.Is(err, smtp.ErrAddress) || errors.Is(err, smtp.ErrTooLarge) {
		return errors.Join(errSendRefused, translateSMTPError(err))
	}
	return errors.Join(connector.ErrUnsent, translateSMTPError(err))
}

func (t smtpTransport) sendAs(context.Context) ([]Alias, error) {
	return t.mailbox.knownAliases(nil)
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

func (smtpTransport) carriesBcc() bool {
	return false
}

func (smtpTransport) needsSentCopy() bool {
	return true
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
