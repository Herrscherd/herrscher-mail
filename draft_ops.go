package mail

import (
	"context"
	"errors"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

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
	return errors.Join(contracts.ErrConnectorUnsent, err)
}

func requireDraftsFolder(call contracts.OperationCall) error {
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

func readDraftEdit(call contracts.OperationCall) draftEdit {
	read := func(name string) given {
		value, ok := call.Value(name)
		return given{value: value, ok: ok}
	}
	return draftEdit{
		id: read(paramID), from: read(paramFrom), to: read(paramRecipients), cc: read(paramCc),
		bcc: read(paramBcc), subject: read(paramSubject), body: read(paramBody), reply: read(paramReply), all: read(paramAll),
	}
}

func draftWrite(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	draft, err := box.drafting().writeDraft(readDraftEdit(call))
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) ownAddress() (string, error) {
	return a.provider.ownAddress(a.draftStore())
}

func drafts(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	found, unreadable, err := box.drafting().visibleDrafts()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	truncated := len(found) > ListMessages
	if truncated {
		found = found[:ListMessages]
	}
	summaries := make([]draftSummary, 0, len(found))
	for index := range found {
		summaries = append(summaries, summaryOf(found[index]))
	}
	return contracts.OperationOutput{Data: summaries, Meta: draftListing{Truncated: truncated, Unreadable: unreadable}}, nil
}

func summaryOf(d mailbox.Draft) draftSummary {
	return draftSummary{ID: d.ID, To: d.To, Cc: d.Cc, Bcc: d.Bcc, Subject: d.Subject, Updated: d.Updated, Attachments: len(d.Attachments)}
}

func draftRead(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	draft, err := box.drafting().visibleDraft(box.draftStore(), identifier)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func attach(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	source, given := call.Source(paramFile)
	if !given {
		return contracts.OperationOutput{}, unsent(contracts.ErrMissingParam)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := box.drafting().attachFile(identifier, name, source)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func detach(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := box.drafting().detachFile(identifier, name)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func discard(open func(*account) *library) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		if err := requireDraftsFolder(call); err != nil {
			return contracts.OperationOutput{}, unsent(err)
		}
		identifier, _ := call.Value(paramID)
		if err := box.drafting().discardDraft(open(box), identifier); err != nil {
			return contracts.OperationOutput{}, err
		}
		return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
	}
}

func draftOperations(probe forgeProbe) []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDraft, Help: "mail.op.draft", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue},
				{Name: paramReply, Help: "mail.param.reply", Role: contracts.ParamValue},
				{Name: paramAll, Help: "mail.param.all", Role: contracts.ParamValue},
				{Name: paramFrom, Help: "mail.param.from", Role: contracts.ParamValue},
				{Name: paramRecipients, Help: "mail.param.recipients", Role: contracts.ParamValue},
				{Name: paramCc, Help: "mail.param.cc", Role: contracts.ParamValue},
				{Name: paramBcc, Help: "mail.param.bcc", Role: contracts.ParamValue},
				{Name: paramSubject, Help: "mail.param.subject", Role: contracts.ParamValue},
				{Name: paramBody, Help: "mail.param.body", Role: contracts.ParamValue},
			},
			MaxDataBytes: listDataBytes,
		}, draftWrite),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDrafts, Help: "mail.op.drafts", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: draftListBytes,
		}, drafts).WithText(draftsText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDraftRead, Help: "mail.op.draft_read", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: listDataBytes,
		}, draftRead).WithText(draftText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationAttach, Help: "mail.op.attach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: contracts.ParamValue, Required: true},
				{Name: paramFile, Help: "mail.param.file", Role: contracts.ParamLocalSource, Required: true},
			},
			MaxBytes: mailbox.MaxAttachmentBytes, MaxDataBytes: listDataBytes,
		}, attach),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDetach, Help: "mail.op.detach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: listDataBytes,
		}, detach),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDiscard, Help: "mail.op.discard", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, discard((*account).draftStore)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationCheck, Help: "mail.op.check", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, check(probe)).WithText(checkText),
	}
}
