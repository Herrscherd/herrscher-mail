package mail

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/mail"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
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

type draftPersist func(*library, mailbox.Draft) error

func saveDraftFile(store *library, draft mailbox.Draft) error {
	return store.SaveDraft(draft)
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

func draftWrite(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	draft, err := box.writeDraft(call)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) writeDraft(call contracts.OperationCall) (mailbox.Draft, error) {
	identifier, given := call.Value(paramID)
	if !given || identifier == "" {
		fresh, err := newDraftID()
		if err != nil {
			return mailbox.Draft{}, err
		}
		identifier, given = fresh, false
	}
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Draft{}, ErrNoDraft
	}
	if err := a.completeReturn(a.draftStore(), a.guards.of(a.root), identifier); err != nil {
		return mailbox.Draft{}, err
	}
	var result mailbox.Draft
	err := a.guards.of(a.root).mutate([]string{identifier}, func() error {
		store := a.draftStore()
		draft, err := a.draftToWrite(store, identifier, given)
		if err != nil {
			return err
		}
		store.SweepAttachments(identifier, draft)
		draft, err = a.applyDraftFields(draft, call)
		if err != nil {
			return err
		}
		if err := store.SaveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func (a *account) draftToWrite(store *library, identifier string, existing bool) (mailbox.Draft, error) {
	if !existing {
		return mailbox.NewDraft(identifier, time.Now()), nil
	}
	return a.editableDraft(store, identifier)
}

func (a *account) editableDraft(store *library, identifier string) (mailbox.Draft, error) {
	queued, err := store.HasOutgoing(identifier)
	if err != nil || queued {
		return mailbox.Draft{}, errors.Join(err, inOutbox(queued))
	}
	return a.visibleDraft(store, identifier)
}

func (a *account) visibleDraft(store *library, identifier string) (mailbox.Draft, error) {
	draft, err := store.Draft(identifier)
	if err != nil {
		return mailbox.Draft{}, err
	}
	if draft.ExcludedBy(a.exclusions) {
		return mailbox.Draft{}, ErrNoDraft
	}
	return draft, nil
}

func (a *account) applyDraftFields(draft mailbox.Draft, call contracts.OperationCall) (mailbox.Draft, error) {
	setField := func(target *string, name string) {
		if value, given := call.Value(name); given {
			*target = value
		}
	}
	if value, given := call.Value(paramFrom); given && value != "" {
		sender, err := a.chooseSender(value)
		if err != nil {
			return mailbox.Draft{}, err
		}
		draft.From = sender
	}
	setField(&draft.To, paramRecipients)
	setField(&draft.Cc, paramCc)
	setField(&draft.Bcc, paramBcc)
	setField(&draft.Subject, paramSubject)
	setField(&draft.Body, paramBody)
	everyone, err := allOption(call)
	if err != nil {
		return mailbox.Draft{}, err
	}
	if reply, given := call.Value(paramReply); given {
		if err := a.answer(&draft, reply, everyone, call); err != nil {
			return mailbox.Draft{}, err
		}
	}
	if draft.From == "" {
		sender, err := a.defaultSender()
		if err != nil {
			return mailbox.Draft{}, err
		}
		draft.From = sender
	}
	if err := validateDraft(draft); err != nil {
		return mailbox.Draft{}, err
	}
	if draft.ExcludedBy(a.exclusions) {
		return mailbox.Draft{}, ErrExcludedAddress
	}
	draft.Updated = time.Now().UTC()
	return draft, nil
}

func allOption(call contracts.OperationCall) (bool, error) {
	value, given := call.Value(paramAll)
	if !given {
		return false, nil
	}
	if value != allRecipientsValue {
		return false, ErrBadChoice
	}
	if _, replying := call.Value(paramReply); !replying {
		return false, ErrAllNeedsReply
	}
	return true, nil
}

func (a *account) ownAddress() (string, error) {
	return a.provider.ownAddress(a)
}

func replyInReplyTo(message mailbox.Message) string {
	inReplyTo := strings.TrimSpace(message.MessageID)
	if !mailbox.IsMessageReference(inReplyTo) {
		return ""
	}
	return inReplyTo
}

func replyReferences(message mailbox.Message) string {
	chain := mailbox.IdentifiersIn(message.References)
	if inReplyTo := replyInReplyTo(message); inReplyTo != "" {
		chain = append(chain, inReplyTo)
	}
	return strings.Join(chain, " ")
}

func (a *account) answer(draft *mailbox.Draft, identifier string, everyone bool, call contracts.OperationCall) error {
	message, err := a.message(identifier)
	if err != nil {
		return err
	}
	_, toGiven := call.Value(paramRecipients)
	_, subjectGiven := call.Value(paramSubject)
	_, ccGiven := call.Value(paramCc)
	copiesCc := everyone && !ccGiven
	if message.AddressesCut && (!toGiven || copiesCc) {
		return ErrCopyRecipients
	}
	draft.ReplyTo = message.ID
	draft.InReplyTo = replyInReplyTo(message)
	draft.References = replyReferences(message)
	draft.ThreadID = message.Thread
	if senderErr := a.answerSender(draft, message, call); senderErr != nil {
		return senderErr
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return err
	}
	if !toGiven {
		draft.To = replyTarget(message, selves)
	}
	if !subjectGiven {
		draft.Subject = replySubject(message.Subject)
	}
	if copiesCc {
		copies, err := withoutAddresses(joinAddresses(message.To, message.Cc), append(selves, mailbox.AddressesIn(draft.To)...))
		if err != nil {
			return err
		}
		draft.Cc = copies
	}
	return nil
}

func (a *account) answerSender(draft *mailbox.Draft, message mailbox.Message, call contracts.OperationCall) error {
	if _, fromGiven := call.Value(paramFrom); fromGiven {
		return nil
	}
	pick, err := a.replySender(message)
	if err != nil || !pick.found {
		return err
	}
	draft.From = pick.from
	return nil
}

func replyTarget(message mailbox.Message, selves []string) string {
	target := replyRecipient(message)
	if !slices.ContainsFunc(mailbox.AddressesIn(target), mailbox.Ownership(selves).Has) {
		return target
	}
	kept, err := withoutAddresses(target, selves)
	if err != nil {
		return target
	}
	if kept != "" {
		return kept
	}
	recipients, err := withoutAddresses(message.To, selves)
	if err != nil {
		return ""
	}
	return recipients
}

func withoutAddresses(list string, selves []string) (string, error) {
	if strings.TrimSpace(list) == "" {
		return "", nil
	}
	addresses, err := mail.ParseAddressList(list)
	if err != nil {
		return "", ErrCopyRecipients
	}
	var kept []string
	dropped := slices.Clone(selves)
	for _, address := range addresses {
		if mailbox.Ownership(dropped).Has(address.Address) {
			continue
		}
		dropped = append(dropped, address.Address)
		kept = append(kept, address.String())
	}
	return strings.Join(kept, ", "), nil
}

func replyRecipient(message mailbox.Message) string {
	if message.ReplyTo != "" {
		return message.ReplyTo
	}
	return message.From
}

func replySubject(subject string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), replySubjectPrefix) {
		return subject
	}
	return "Re: " + subject
}

func joinAddresses(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, ", ")
}

func drafts(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	found, unreadable, err := box.visibleDrafts()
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

func (a *account) visibleDrafts() ([]mailbox.Draft, []string, error) {
	store := a.draftStore()
	ids, err := store.DraftIDs()
	if err != nil {
		return nil, nil, err
	}
	var kept []mailbox.Draft
	var unreadable []string
	for _, identifier := range ids {
		draft, err := store.Draft(identifier)
		if errors.Is(err, ErrUnreadableDraft) {
			unreadable = append(unreadable, identifier)
			continue
		}
		if errors.Is(err, ErrNoDraft) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !draft.ExcludedBy(a.exclusions) {
			kept = append(kept, draft)
		}
	}
	slices.SortFunc(kept, func(x, y mailbox.Draft) int {
		return cmp.Or(y.Updated.Compare(x.Updated), strings.Compare(x.ID, y.ID))
	})
	return kept, unreadable, nil
}

func draftRead(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	draft, err := box.visibleDraft(box.draftStore(), identifier)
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
	draft, err := box.attachFile(identifier, name, source)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) attachFile(identifier, rawName string, source io.Reader) (mailbox.Draft, error) {
	return a.attachFileWith(identifier, rawName, source, saveDraftFile)
}

func (a *account) attachFileWith(identifier, rawName string, source io.Reader, persist draftPersist) (mailbox.Draft, error) {
	name, err := mailbox.AttachmentName(rawName)
	if err != nil {
		return mailbox.Draft{}, refusalError(err)
	}
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Draft{}, ErrNoDraft
	}
	store := a.draftStore()
	if returnErr := a.completeReturn(store, a.guards.of(a.root), identifier); returnErr != nil {
		return mailbox.Draft{}, returnErr
	}
	if _, visibleErr := a.editableDraft(store, identifier); visibleErr != nil {
		return mailbox.Draft{}, visibleErr
	}
	staged, err := store.StageAttachment(identifier, source)
	if err != nil {
		return mailbox.Draft{}, err
	}
	var result mailbox.Draft
	err = a.guards.of(a.root).mutate([]string{identifier}, func() error {
		var placeErr error
		result, placeErr = a.placeAttachment(store, identifier, name, staged, persist)
		return placeErr
	})
	if err != nil {
		return mailbox.Draft{}, errors.Join(err, store.AbandonStaged(identifier, staged))
	}
	return result, nil
}

func (a *account) placeAttachment(store *library, identifier, name string, staged disk.StagedAttachment, persist draftPersist) (mailbox.Draft, error) {
	draft, err := a.editableDraft(store, identifier)
	if err != nil {
		return mailbox.Draft{}, err
	}
	replacing := draft.HasAttachment(name)
	if !replacing && len(draft.Attachments) >= mailbox.MaxDraftAttachments {
		return mailbox.Draft{}, ErrTooManyAttachments
	}
	store.SweepAttachments(identifier, draft)
	file, err := newDraftID()
	if err != nil {
		return mailbox.Draft{}, err
	}
	if err := store.PlaceStaged(identifier, staged, file); err != nil {
		return mailbox.Draft{}, err
	}
	draft.SetAttachment(mailbox.DraftAttachment{Name: name, File: file, Size: staged.Size})
	draft.Updated = time.Now().UTC()
	if err := persist(store, draft); err != nil {
		return mailbox.Draft{}, errors.Join(err, store.RemoveAttachment(identifier, file))
	}
	return draft, nil
}

func detach(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := box.detachFile(identifier, name)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) detachFile(identifier, name string) (mailbox.Draft, error) {
	var result mailbox.Draft
	store := a.draftStore()
	if err := a.completeReturn(store, a.guards.of(a.root), identifier); err != nil {
		return mailbox.Draft{}, err
	}
	err := a.guards.of(a.root).mutate([]string{identifier}, func() error {
		draft, err := a.editableDraft(store, identifier)
		if err != nil {
			return err
		}
		store.SweepAttachments(identifier, draft)
		if !draft.DropAttachment(name) {
			return ErrNoAttachment
		}
		draft.Updated = time.Now().UTC()
		if err := store.SaveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func discard(open func(*account) *library) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		if err := requireDraftsFolder(call); err != nil {
			return contracts.OperationOutput{}, unsent(err)
		}
		identifier, _ := call.Value(paramID)
		if err := box.discardDraft(open(box), identifier); err != nil {
			return contracts.OperationOutput{}, err
		}
		return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
	}
}

func (a *account) discardDraft(store *library, identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return unsent(ErrNoDraft)
	}
	if err := a.completeReturn(store, a.guards.of(a.root), identifier); err != nil {
		return unsent(err)
	}
	return a.guards.of(a.root).mutate([]string{identifier}, func() error {
		if queued, err := store.HasOutgoing(identifier); err != nil || queued {
			return errors.Join(err, inOutbox(queued))
		}
		if _, err := store.Draft(identifier); err != nil && !errors.Is(err, ErrUnreadableDraft) {
			return unsent(err)
		}
		return store.DiscardDraft(identifier)
	})
}

func inOutbox(queued bool) error {
	if queued {
		return ErrInOutbox
	}
	return nil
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
