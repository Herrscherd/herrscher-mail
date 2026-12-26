package mail

import (
	"context"
	"errors"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	resolvedSent  = "sent"
	resolvedDraft = "draft"
)

func (l *library) Outgoing(identifier string) (mailbox.Outgoing, error) {
	record, err := l.Store.Outgoing(identifier)
	return record, outgoingRefusal(err)
}

func outgoingRefusal(err error) error {
	if errors.Is(err, mailbox.ErrAbsent) {
		return ErrNoOutgoing
	}
	if _, unreadable := errors.AsType[*mailbox.UnreadableError](err); unreadable {
		return ErrUnreadableOutbox
	}
	return err
}

func (a *account) queue(ctx context.Context, probe *forgeProbe, call contracts.OperationCall, departs time.Time) (contracts.OperationOutput, error) {
	if err := a.refuseWrites(); err != nil {
		return contracts.OperationOutput{}, err
	}
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	if !mailbox.ValidMessageID(identifier) {
		return contracts.OperationOutput{}, unsent(ErrNoDraft)
	}
	store := a.draftStore()
	guard := a.guards.of(a.root)
	if err := a.completeReturn(store, guard, identifier); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	draft, err := a.drafting().visibleDraft(store, identifier)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	if err = a.checkAlerts(ctx, probe, call, draft); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	messageID, err := newMessageID(draft.From)
	if err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	var record mailbox.Outgoing
	err = guard.mutate([]string{identifier}, func() error {
		queued, queueErr := a.queueLocked(store, identifier, draft, messageID, departs)
		record = queued
		return queueErr
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: outboxEntryOf(record)}, nil
}

func (a *account) checkAlerts(ctx context.Context, probe *forgeProbe, call contracts.OperationCall, draft mailbox.Draft) error {
	if probe == nil {
		return nil
	}
	accepted, err := acceptedAlerts(call)
	if err != nil {
		return err
	}
	own, err := a.ownAddress()
	if err != nil {
		return err
	}
	if pending := mailbox.Unaccepted(draftAlerts(ctx, *probe, draft, own), accepted); len(pending) > 0 {
		return alertsPendingError{codes: pending}
	}
	return nil
}

func (a *account) queueLocked(store *library, identifier string, draft mailbox.Draft, messageID string, departs time.Time) (mailbox.Outgoing, error) {
	if queued, err := store.HasOutgoing(identifier); err != nil || queued {
		return mailbox.Outgoing{}, unsent(errors.Join(err, ifQueued(queued)))
	}
	current, err := a.drafting().visibleDraft(store, identifier)
	if err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if !current.Updated.Equal(draft.Updated) {
		return mailbox.Outgoing{}, unsent(ErrDraftChanged)
	}
	delete(a.guards.of(a.root).retryAt, identifier)
	record := mailbox.Queue(identifier, messageID, current, departs, time.Now())
	outgoing, err := a.outgoingBytes(store, mailbox.Outgoing{ID: identifier, Draft: current, MessageID: messageID}, time.Now())
	if err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if err := remoteError(gmail.CheckSize(len(outgoing))); err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if err := store.SaveOutgoing(record); err != nil {
		return mailbox.Outgoing{}, rollbackQueue(store, identifier, err)
	}
	if err := store.RemoveDraft(identifier); err != nil {
		return mailbox.Outgoing{}, rollbackQueue(store, identifier, err)
	}
	return record, nil
}

func rollbackQueue(store *library, identifier string, cause error) error {
	if err := store.RemoveOutgoing(identifier); err != nil {
		return errors.Join(cause, err)
	}
	return unsent(cause)
}

func ifQueued(queued bool) error {
	if queued {
		return ErrAlreadyQueued
	}
	return nil
}

func outboxEntryOf(record mailbox.Outgoing) mailbox.OutgoingEntry {
	return record.Entry(false, outgoingAddresses(record))
}

func outgoingAddresses(record mailbox.Outgoing) string {
	return mailbox.JoinAddresses(record.Draft.To, record.Draft.Cc, record.Draft.Bcc)
}

func (a *account) cancelOutgoing(identifier string, now time.Time) error {
	if err := a.refuseWrites(); err != nil {
		return err
	}
	if !mailbox.ValidMessageID(identifier) {
		return unsent(ErrNoOutgoing)
	}
	return a.cancelWith(a.draftStore(), identifier, now)
}

func (a *account) cancelWith(store *library, identifier string, now time.Time) error {
	guard := a.guards.of(a.root)
	return guard.mutate([]string{identifier}, func() error {
		record, err := store.Outgoing(identifier)
		if err != nil {
			return unsent(err)
		}
		switch {
		case record.State == mailbox.OutgoingReturning:
			return a.finishPending(store, guard, record)
		case record.Cancellable(now):
			returning, err := a.beginReturn(store, record, nil)
			if err != nil {
				return unsent(err)
			}
			return a.finishPending(store, guard, returning)
		default:
			return unsent(ErrCancelTooLate)
		}
	})
}

func (a *account) resolveOutgoing(identifier, choice string) error {
	if err := a.refuseWrites(); err != nil {
		return err
	}
	if !mailbox.ValidMessageID(identifier) {
		return ErrNoOutgoing
	}
	if choice != resolvedSent && choice != resolvedDraft {
		return ErrBadChoice
	}
	return a.resolveWith(a.draftStore(), identifier, choice)
}

func (a *account) resolveWith(store *library, identifier, choice string) error {
	guard := a.guards.of(a.root)
	return guard.mutate([]string{identifier}, func() error {
		record, err := store.Outgoing(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			return resolveUnreadable(store, identifier, choice)
		}
		if err != nil {
			return err
		}
		if !record.Resolvable() {
			return ErrNotUncertain
		}
		if choice == resolvedDraft {
			return a.returnRecord(store, guard, record, nil)
		}
		return resolveSentRecord(store, identifier)
	})
}

func resolveUnreadable(store *library, identifier, choice string) error {
	if choice != resolvedSent {
		return ErrNotUncertain
	}
	return resolveSentRecord(store, identifier)
}

func resolveSentRecord(store *library, identifier string) error {
	if err := store.DiscardDraft(identifier); err != nil {
		return err
	}
	return store.RemoveOutgoing(identifier)
}

func (a *account) outboxEntries() (mailbox.OutgoingListing, error) {
	store := a.draftStore()
	index, err := store.OutgoingIDs()
	if err != nil {
		return mailbox.OutgoingListing{}, err
	}
	entries := make([]mailbox.OutgoingEntry, 0, len(index.IDs)+len(index.Names))
	for _, identifier := range index.IDs {
		record, err := store.Outgoing(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			entries = append(entries, mailbox.OutgoingEntry{ID: identifier, State: mailbox.OutgoingUnreadable})
			continue
		}
		if err != nil {
			return mailbox.OutgoingListing{}, err
		}
		entries = append(entries, record.Entry(record.Draft.ExcludedBy(a.exclusions), outgoingAddresses(record)))
	}
	for _, name := range index.Names {
		entries = append(entries, mailbox.OutgoingEntry{ID: strings.TrimSuffix(name, ".json"), State: mailbox.OutgoingUnreadable})
	}
	return mailbox.ListOutgoing(entries), nil
}

func send(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		return box.queue(ctx, &probe, call, time.Now().Add(mailbox.DepartDelay))
	}
}

func schedule(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		raw, _ := call.Value(paramUntil)
		scheduled, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return contracts.OperationOutput{}, unsent(ErrBadSnoozeDate)
		}
		if !scheduled.After(time.Now()) {
			return contracts.OperationOutput{}, unsent(ErrScheduleNotFuture)
		}
		return box.queue(ctx, &probe, call, scheduled.Add(mailbox.DepartDelay))
	}
}

func cancel(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	if err := box.cancelOutgoing(identifier, time.Now()); err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func resolve(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	choice, _ := call.Value(paramAs)
	if err := box.resolveOutgoing(identifier, choice); err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func outbox(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	listing, err := box.outboxEntries()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func acceptedAlerts(call contracts.OperationCall) ([]mailbox.AlertCode, error) {
	raw, given := call.Value(paramAccept)
	if !given || raw == "" {
		return nil, nil
	}
	var accepted []mailbox.AlertCode
	for _, text := range strings.Split(raw, ",") {
		code, known := mailbox.ParseAlertCode(strings.TrimSpace(text))
		if !known {
			return nil, ErrBadChoice
		}
		accepted = append(accepted, code)
	}
	return accepted, nil
}

type alertsPendingError struct {
	codes []mailbox.AlertCode
}

func (e alertsPendingError) Error() string {
	return "the draft raises alerts not accepted: " + alertCodesText(e.codes)
}

func (e alertsPendingError) MessageKey() string {
	return keyAlertsPending
}

func (e alertsPendingError) MessageParams() map[string]any {
	return map[string]any{"codes": alertCodesText(e.codes)}
}

func alertCodesText(codes []mailbox.AlertCode) string {
	texts := make([]string, 0, len(codes))
	for _, code := range codes {
		texts = append(texts, string(code))
	}
	return strings.Join(texts, ", ")
}

func sendOperations(probe forgeProbe) []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSend, Help: "mail.op.send", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, send(probe)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSchedule, Help: "mail.op.schedule", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramUntil, Help: "mail.param.schedule_until", Role: contracts.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, schedule(probe)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationCancel, Help: "mail.op.cancel", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, cancel),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationResolve, Help: "mail.op.resolve", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params: []contracts.OperationParam{
				mailboxParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAs, Help: "mail.param.as", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, resolve),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationOutbox, Help: "mail.op.outbox", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, outbox).WithText(outboxText),
	}
}
