package mail

import (
	"context"
	"errors"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type draftSummary struct {
	ID          string    `json:"id"`
	To          string    `json:"to"`
	Cc          string    `json:"cc"`
	Bcc         string    `json:"bcc"`
	Subject     string    `json:"subject"`
	Updated     time.Time `json:"updated"`
	Attachments int       `json:"attachments"`
}

type draftListing struct {
	Truncated  bool     `json:"truncated"`
	Unreadable []string `json:"unreadable,omitempty"`
}

func unsent(err error) error {
	var pending returnPendingError
	if err == nil || errors.As(err, &pending) {
		return err
	}
	return errors.Join(connector.ErrUnsent, err)
}

func requireDraftsFolder(call connector.OperationCall) error {
	if call.Path(paramFolder).String() != mailbox.FolderDrafts {
		return ErrUnknownFolder
	}
	return nil
}

type given struct {
	value string
	ok    bool
}

type draftEdit struct {
	id, from, to, cc, bcc, subject, body, reply, all given
}

func readDraftEdit(call connector.OperationCall) draftEdit {
	read := func(name string) given {
		value, ok := call.Value(name)
		return given{value: value, ok: ok}
	}
	return draftEdit{
		id: read(paramID), from: read(paramFrom), to: read(paramRecipients), cc: read(paramCc),
		bcc: read(paramBcc), subject: read(paramSubject), body: read(paramBody), reply: read(paramReply), all: read(paramAll),
	}
}

func draftWrite(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	draft, err := box.drafting().writeDraft(ctx, readDraftEdit(call))
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	return connector.OperationOutput{Data: draft}, nil
}

func (a *account) ownAddress() (string, error) {
	return a.provider.ownAddress(a.draftStore())
}

func drafts(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	found, unreadable, err := box.drafting().visibleDrafts()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	truncated := len(found) > ListMessages
	if truncated {
		found = found[:ListMessages]
	}
	summaries := make([]draftSummary, 0, len(found))
	for index := range found {
		summaries = append(summaries, summaryOf(found[index]))
	}
	return connector.OperationOutput{Data: summaries, Meta: draftListing{Truncated: truncated, Unreadable: unreadable}}, nil
}

func summaryOf(d mailbox.Draft) draftSummary {
	return draftSummary{ID: d.ID, To: d.To, Cc: d.Cc, Bcc: d.Bcc, Subject: d.Subject, Updated: d.Updated, Attachments: len(d.Attachments)}
}

func draftRead(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	draft, err := box.drafting().visibleDraft(box.draftStore(), identifier)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: draft}, nil
}

func attach(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	source, given := call.Source(paramFile)
	if !given {
		return connector.OperationOutput{}, unsent(connector.ErrMissingParam)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	asLink, err := attachmentAsLink(call)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	draft, err := box.drafting().attachFile(ctx, identifier, name, asLink, source)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	return connector.OperationOutput{Data: draft}, nil
}

func attachmentAsLink(call connector.OperationCall) (bool, error) {
	raw, _ := call.Value(paramAs)
	switch raw {
	case "":
		return false, nil
	case attachAsLink:
		return true, nil
	default:
		return false, ErrBadChoice
	}
}

func detach(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := box.drafting().detachFile(ctx, identifier, name)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	return connector.OperationOutput{Data: draft}, nil
}

func discard(open func(*account) *library) func(context.Context, *account, connector.OperationCall) (connector.OperationOutput, error) {
	return func(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
		if err := requireDraftsFolder(call); err != nil {
			return connector.OperationOutput{}, unsent(err)
		}
		identifier, _ := call.Value(paramID)
		if err := box.drafting().discardDraft(ctx, open(box), identifier); err != nil {
			return connector.OperationOutput{}, err
		}
		return connector.OperationOutput{Data: editResult{Changed: 1}}, nil
	}
}

func draftOperations(probe forgeProbe) []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationDraft, Help: "mail.op.draft", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue},
				{Name: paramReply, Help: "mail.param.reply", Role: connector.ParamValue},
				{Name: paramAll, Help: "mail.param.all", Role: connector.ParamValue},
				{Name: paramFrom, Help: "mail.param.from", Role: connector.ParamValue},
				{Name: paramRecipients, Help: "mail.param.recipients", Role: connector.ParamValue},
				{Name: paramCc, Help: "mail.param.cc", Role: connector.ParamValue},
				{Name: paramBcc, Help: "mail.param.bcc", Role: connector.ParamValue},
				{Name: paramSubject, Help: "mail.param.subject", Role: connector.ParamValue},
				{Name: paramBody, Help: "mail.param.body", Role: connector.ParamValue},
			},
			MaxDataBytes: listDataBytes,
		}, draftWrite),
		connector.NewOperation(connector.OperationSpec{
			Name: operationDrafts, Help: "mail.op.drafts", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: draftListBytes,
		}, drafts).WithText(shownText(draftsText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationDraftRead, Help: "mail.op.draft_read", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true}},
			MaxDataBytes: listDataBytes,
		}, draftRead).WithText(shownText(draftText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationAttach, Help: "mail.op.attach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: connector.ParamValue, Required: true},
				{Name: paramFile, Help: "mail.param.file", Role: connector.ParamLocalSource, Required: true},
				{Name: paramAs, Help: "mail.param.attach_as", Role: connector.ParamValue},
			},
			MaxBytes: mailbox.MaxAttachmentBytes, MaxDataBytes: listDataBytes,
		}, attach),
		connector.NewOperation(connector.OperationSpec{
			Name: operationDetach, Help: "mail.op.detach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: connector.ParamValue, Required: true},
			},
			MaxDataBytes: listDataBytes,
		}, detach),
		connector.NewOperation(connector.OperationSpec{
			Name: operationDiscard, Help: "mail.op.discard", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, discard((*account).draftStore)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationCheck, Help: "mail.op.check", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, check(probe)).WithText(shownText(checkText)),
		slotOperation(),
	}
}
