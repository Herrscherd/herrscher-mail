package mail

import (
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

func readable(message mailbox.Message) mailbox.Message {
	return displayed(message).Bounded()
}

func displayed(message mailbox.Message) mailbox.Message {
	message.From = mimetext.DisplayAddresses(message.From)
	message.Sender = mimetext.DisplayAddresses(message.Sender)
	message.ReplyTo = mimetext.DisplayAddresses(message.ReplyTo)
	message.To = mimetext.DisplayAddresses(message.To)
	message.Cc = mimetext.DisplayAddresses(message.Cc)
	message.Bcc = mimetext.DisplayAddresses(message.Bcc)
	message.Subject = mimetext.DecodeText(message.Subject)
	for index := range message.Attachments {
		message.Attachments[index].Name = mimetext.DecodeText(message.Attachments[index].Name)
	}
	return message
}
