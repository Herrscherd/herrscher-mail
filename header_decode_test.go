package mail

import (
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheSearchMetadataSubjectIsDecodedAndItsAddressesAreNot(t *testing.T) {
	metadata := metadataResult(mailbox.Message{
		Subject: "=?UTF-8?Q?Facture_=C3=A9t=C3=A9?=",
		From:    "=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>",
	})
	if metadata.Subject != "Facture été" {
		t.Errorf("subject = %q, want the decoded subject", metadata.Subject)
	}
	if metadata.From != "jean@shop.example" {
		t.Errorf("from = %q, want the bare address", metadata.From)
	}
}

func TestAttachmentNamesAreDecodedAndKeepTheirExtension(t *testing.T) {
	message := readable(mailbox.Message{Attachments: []mailbox.Attachment{
		{Part: "1", Type: "application/pdf", Name: "=?UTF-8?Q?facture_=C3=A9t=C3=A9.pdf?="},
	}})
	if len(message.Attachments) != 1 || message.Attachments[0].Name != "facture été.pdf" {
		t.Fatalf("attachments = %+v, want the decoded name", message.Attachments)
	}
}
