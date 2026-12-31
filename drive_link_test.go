package mail

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func attachAs(t *testing.T, instance *connector.Instance, config connector.Config, id, name, as string) (mailbox.Draft, error) {
	t.Helper()
	call := draftCall(t, config, map[string]string{paramID: id, paramAttachmentName: name, paramAs: as})
	call.Sources = map[string]io.Reader{paramFile: strings.NewReader("contenu")}
	call.MaxBytes = mailbox.MaxAttachmentBytes
	output, err := instance.Run(context.Background(), operationAttach, call)
	if err != nil {
		return mailbox.Draft{}, err
	}
	return decoded[mailbox.Draft](t, output.Data), nil
}

func linkDraft(t *testing.T, instance *connector.Instance, config connector.Config, bcc string) mailbox.Draft {
	t.Helper()
	values := map[string]string{
		paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Dossier", paramBody: "Voir le lien",
	}
	if bcc != "" {
		values[paramBcc] = bcc
	}
	draft := createDraft(t, instance, config, values)
	added, err := attachAs(t, instance, config, draft.ID, "rapport.pdf", attachAsLink)
	if err != nil {
		t.Fatalf("attach as link = %v", err)
	}
	return added
}

func TestAttachAsLinkMarksTheAttachmentAndTheDefaultDoesNot(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	linked, err := attachAs(t, instance, config, id, "rapport.pdf", attachAsLink)
	if err != nil {
		t.Fatal(err)
	}
	if len(linked.Attachments) != 1 || !linked.Attachments[0].Link {
		t.Fatalf("attachments = %+v, want one link", linked.Attachments)
	}
	plain, err := attachAs(t, instance, config, id, "notes.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Attachments[1].Link || !plain.HasLink() {
		t.Fatalf("attachments = %+v, want the default kept as an attachment beside the link", plain.Attachments)
	}
}

func TestAnUnknownAttachChoiceIsRefusedBeforeAnyCopy(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	id := createDraft(t, instance, config, nil).ID
	if _, err := attachAs(t, instance, config, id, "rapport.pdf", "cloud"); !errors.Is(err, ErrBadChoice) {
		t.Fatalf("attach as cloud = %v, want ErrBadChoice", err)
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: id})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[mailbox.Draft](t, read.Data); len(got.Attachments) != 0 {
		t.Fatalf("attachments = %+v, want none", got.Attachments)
	}
}

func TestSendAndScheduleRefuseALinkWithARecipientInCopyHidden(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := linkDraft(t, instance, config, "caché@partner.test")
	if err := runSend(t, instance, config, draft.ID); !errors.Is(err, ErrLinkBcc) {
		t.Fatalf("send = %v, want ErrLinkBcc", err)
	}
	values := map[string]string{paramID: draft.ID, paramUntil: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	if _, err := runDraftOp(t, instance, config, operationSchedule, values); !errors.Is(err, ErrLinkBcc) {
		t.Fatalf("schedule = %v, want ErrLinkBcc", err)
	}
}

func TestSendNeedsTheLinkAccessAcceptedAndNamesNoAddressInTheRefusal(t *testing.T) {
	instance, _, config, _ := driveOutbox(t, fakePeers{value: newFakeDrive()}, "drive")
	draft := linkDraft(t, instance, config, "")
	err := runSend(t, instance, config, draft.ID)
	var pending alertsPendingError
	if !errors.As(err, &pending) {
		t.Fatalf("send = %v, want alerts pending", err)
	}
	codes, isString := pending.MessageParams()["codes"].(string)
	if !isString || !strings.Contains(codes, string(mailbox.AlertLinkAccess)) {
		t.Errorf("codes = %v, want %s among them", codes, mailbox.AlertLinkAccess)
	}
	if strings.Contains(pending.Error(), "partner.test") {
		t.Errorf("the refusal names an address: %s", pending.Error())
	}
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, instance, config, operationSend, values); err != nil {
		t.Fatalf("send accepting the link = %v", err)
	}
}

func TestCheckNamesTheRecipientsThatAALinkWouldReach(t *testing.T) {
	instance, _, config, _ := outboxFixture(t)
	draft := linkDraft(t, instance, config, "")
	output, err := runDraftOp(t, instance, config, operationCheck, map[string]string{paramID: draft.ID})
	if err != nil {
		t.Fatal(err)
	}
	alerts := decoded[checkResult](t, output.Data).Alerts
	idx := slices.IndexFunc(alerts, func(item mailbox.Alert) bool { return item.Code == mailbox.AlertLinkAccess })
	if idx < 0 || alerts[idx].Addresses != "alice@partner.test" {
		t.Fatalf("check alerts = %+v, want the link alert with the recipient", alerts)
	}
}

func TestADraftReadShowsALinkAsALink(t *testing.T) {
	text, err := draftText(testView(t, mailbox.Draft{
		Attachments: []mailbox.DraftAttachment{{Name: "a.pdf", Size: 3, Link: true}, {Name: "b.txt", Size: 4}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "mail.draft.link") || !strings.Contains(text, "mail.draft.attachment") {
		t.Fatalf("draft text = %q, want the link and the attachment keys", text)
	}
}
