package mail

import "testing"

func TestAttachmentNamesAreDecodedAndKeepTheirExtension(t *testing.T) {
	raw := rawMessage{Payload: messagePart{MimeType: "multipart/mixed", Parts: []messagePart{
		{PartID: "1", MimeType: "application/pdf", Filename: "=?UTF-8?Q?facture_=C3=A9t=C3=A9.pdf?="},
	}}}
	message := newMessage(raw)
	if len(message.Attachments) != 1 || message.Attachments[0].Name != "facture été.pdf" {
		t.Fatalf("attachments = %+v, want the decoded name", message.Attachments)
	}
}

func TestTheSearchMetadataSubjectIsDecodedAndItsAddressesAreNot(t *testing.T) {
	raw := rawMessage{Payload: messagePart{Headers: []header{
		{Name: "Subject", Value: "=?UTF-8?Q?Facture_=C3=A9t=C3=A9?="},
		{Name: "From", Value: "=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>"},
	}}}
	metadata := raw.metadataResult()
	if metadata.Subject != "Facture été" {
		t.Errorf("subject = %q, want the decoded subject", metadata.Subject)
	}
	if metadata.From != "jean@shop.example" {
		t.Errorf("from = %q, want the bare address", metadata.From)
	}
}
