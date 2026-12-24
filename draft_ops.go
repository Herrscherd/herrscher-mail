package mail

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type draftSummary struct {
	ID          string    `json:"id"`
	To          string    `json:"to"`
	Subject     string    `json:"subject"`
	Updated     time.Time `json:"updated"`
	Attachments int       `json:"attachments"`
}

func unsent(err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(contracts.ErrConnectorUnsent, err)
}

func requireDraftsFolder(call contracts.OperationCall) error {
	if call.Path(paramFolder).String() != folderDrafts {
		return ErrUnknownFolder
	}
	return nil
}

func draftWrite(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	draft, err := mailbox.writeDraft(call)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) writeDraft(call contracts.OperationCall) (Draft, error) {
	identifier, given := call.Value(paramID)
	if !given || identifier == "" {
		fresh, err := newDraftID()
		if err != nil {
			return Draft{}, err
		}
		identifier, given = fresh, false
	}
	if !validMessageID(identifier) {
		return Draft{}, ErrNoDraft
	}
	var result Draft
	err := a.guards.of(a.root).mutate([]string{identifier}, func() error {
		store := draftStore(a.root)
		draft, err := a.draftToWrite(store, identifier, given)
		if err != nil {
			return err
		}
		draft, err = a.applyDraftFields(draft, call)
		if err != nil {
			return err
		}
		if err := store.saveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func (a *account) draftToWrite(store *library, identifier string, existing bool) (Draft, error) {
	if !existing {
		return newDraft(identifier), nil
	}
	return a.visibleDraft(store, identifier)
}

func (a *account) visibleDraft(store *library, identifier string) (Draft, error) {
	draft, err := store.loadDraft(identifier)
	if err != nil {
		return Draft{}, err
	}
	if draft.excludedBy(a.exclusions) {
		return Draft{}, ErrNoDraft
	}
	return draft, nil
}

func (a *account) applyDraftFields(draft Draft, call contracts.OperationCall) (Draft, error) {
	setField := func(target *string, name string) {
		if value, given := call.Value(name); given {
			*target = value
		}
	}
	setField(&draft.From, paramFrom)
	setField(&draft.To, paramRecipients)
	setField(&draft.Cc, paramCc)
	setField(&draft.Bcc, paramBcc)
	setField(&draft.Subject, paramSubject)
	setField(&draft.Body, paramBody)
	if reply, given := call.Value(paramReply); given {
		if err := a.answer(&draft, reply, call); err != nil {
			return Draft{}, err
		}
	}
	if err := draft.validate(); err != nil {
		return Draft{}, err
	}
	if draft.excludedBy(a.exclusions) {
		return Draft{}, ErrExcludedAddress
	}
	draft.Updated = time.Now().UTC()
	return draft, nil
}

func (a *account) answer(draft *Draft, identifier string, call contracts.OperationCall) error {
	message, err := a.message(identifier)
	if err != nil {
		return err
	}
	draft.ReplyTo = message.ID
	draft.InReplyTo = message.MessageID
	draft.References = strings.TrimSpace(message.References + " " + message.MessageID)
	if _, given := call.Value(paramRecipients); !given {
		draft.To = replyRecipient(message)
	}
	if _, given := call.Value(paramSubject); !given {
		draft.Subject = replySubject(message.Subject)
	}
	if everyone, _ := call.Value(paramAll); everyone == allRecipientsValue {
		if _, given := call.Value(paramCc); !given {
			draft.Cc = joinAddresses(message.To, message.Cc)
		}
	}
	return nil
}

func replyRecipient(message Message) string {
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

func drafts(_ context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	found, err := mailbox.visibleDrafts()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	summaries := make([]draftSummary, 0, len(found))
	for index := range found {
		summaries = append(summaries, found[index].summary())
	}
	return contracts.OperationOutput{Data: summaries}, nil
}

func (d *Draft) summary() draftSummary {
	return draftSummary{ID: d.ID, To: d.To, Subject: d.Subject, Updated: d.Updated, Attachments: len(d.Attachments)}
}

func (a *account) visibleDrafts() ([]Draft, error) {
	store := draftStore(a.root)
	ids, err := store.draftIDs()
	if err != nil {
		return nil, err
	}
	var kept []Draft
	for _, identifier := range ids {
		draft, err := store.loadDraft(identifier)
		if err != nil {
			return nil, err
		}
		if !draft.excludedBy(a.exclusions) {
			kept = append(kept, draft)
		}
	}
	slices.SortFunc(kept, func(x, y Draft) int { return y.Updated.Compare(x.Updated) })
	return kept, nil
}

func draftRead(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	draft, err := mailbox.visibleDraft(draftStore(mailbox.root), identifier)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func attach(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	source, given := call.Source(paramFile)
	if !given {
		return contracts.OperationOutput{}, unsent(contracts.ErrMissingParam)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := mailbox.attachFile(identifier, name, source)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) attachFile(identifier, rawName string, source io.Reader) (Draft, error) {
	name, err := attachmentName(rawName)
	if err != nil {
		return Draft{}, err
	}
	if !validMessageID(identifier) {
		return Draft{}, ErrNoDraft
	}
	var result Draft
	err = a.guards.of(a.root).mutate([]string{identifier}, func() error {
		store := draftStore(a.root)
		draft, loadErr := a.visibleDraft(store, identifier)
		if loadErr != nil {
			return loadErr
		}
		if _, replacing := draft.attachment(name); !replacing && len(draft.Attachments) >= maxDraftAttachments {
			return ErrTooManyAttachments
		}
		size, storeErr := store.storeAttachment(identifier, name, source)
		if storeErr != nil {
			return storeErr
		}
		draft.setAttachment(draftAttachment{Name: name, Size: size})
		draft.Updated = time.Now().UTC()
		if saveErr := store.saveDraft(draft); saveErr != nil {
			return errors.Join(saveErr, store.removeAttachment(identifier, name))
		}
		result = draft
		return nil
	})
	return result, err
}

func detach(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	name, _ := call.Value(paramAttachmentName)
	draft, err := mailbox.detachFile(identifier, name)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: draft}, nil
}

func (a *account) detachFile(identifier, name string) (Draft, error) {
	var result Draft
	err := a.guards.of(a.root).mutate([]string{identifier}, func() error {
		store := draftStore(a.root)
		draft, err := a.visibleDraft(store, identifier)
		if err != nil {
			return err
		}
		if !draft.dropAttachment(name) {
			return ErrNoAttachment
		}
		draft.Updated = time.Now().UTC()
		if err := store.saveDraft(draft); err != nil {
			return err
		}
		if err := store.removeAttachment(identifier, name); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func discard(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	if err := mailbox.discardDraft(identifier); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func (a *account) discardDraft(identifier string) error {
	if !validMessageID(identifier) {
		return ErrNoDraft
	}
	return a.guards.of(a.root).mutate([]string{identifier}, func() error {
		store := draftStore(a.root)
		if _, err := store.loadDraft(identifier); err != nil {
			return err
		}
		return store.discardDraft(identifier)
	})
}
