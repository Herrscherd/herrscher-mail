package mail

import (
	"context"
	"errors"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	resolvedSent  = "sent"
	resolvedDraft = "draft"
)

type outbox struct {
	box        *account
	store      *library
	guard      *mailboxGuard
	exclusions mailbox.Exclusions
	courier    courier
}

func (a *account) outbox() *outbox {
	return &outbox{box: a, store: a.draftStore(), guard: a.guards.of(a.root), exclusions: a.exclusions, courier: a.courier}
}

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

func (o *outbox) queue(ctx context.Context, probe *forgeProbe, call connector.OperationCall, departs time.Time) (connector.OperationOutput, error) {
	if err := o.box.refuseSends(); err != nil {
		return connector.OperationOutput{}, err
	}
	if err := requireDraftsFolder(call); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	if !mailbox.ValidMessageID(identifier) {
		return connector.OperationOutput{}, unsent(ErrNoDraft)
	}
	if err := o.completeReturn(ctx, identifier); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	draft, err := o.box.drafting().visibleDraft(o.store, identifier)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	if draft.HasLink() && strings.TrimSpace(draft.Bcc) != "" {
		return connector.OperationOutput{}, unsent(ErrLinkBcc)
	}
	if draft.HasLink() && o.box.drive.IsZero() {
		return connector.OperationOutput{}, unsent(ErrDriveUndeclared)
	}
	if err = o.checkAlerts(ctx, probe, call, draft); err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	messageID, err := newMessageID(draft.From)
	if err != nil {
		return connector.OperationOutput{}, unsent(err)
	}
	var record mailbox.Outgoing
	err = o.guard.mutate([]string{identifier}, func() error {
		queued, queueErr := o.queueLocked(identifier, draft, messageID, departs)
		record = queued
		return queueErr
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: outboxEntryOf(record)}, nil
}

func (o *outbox) checkAlerts(ctx context.Context, probe *forgeProbe, call connector.OperationCall, draft mailbox.Draft) error {
	if probe == nil {
		return nil
	}
	accepted, err := acceptedAlerts(call)
	if err != nil {
		return err
	}
	own, err := o.box.ownAddress()
	if err != nil {
		return err
	}
	if pending := mailbox.Unaccepted(draftAlerts(ctx, *probe, draft, own), accepted); len(pending) > 0 {
		return alertsPendingError{codes: pending}
	}
	return nil
}

func (o *outbox) queueLocked(identifier string, draft mailbox.Draft, messageID string, departs time.Time) (mailbox.Outgoing, error) {
	if queued, err := o.store.HasOutgoing(identifier); err != nil || queued {
		return mailbox.Outgoing{}, unsent(errors.Join(err, ifQueued(queued)))
	}
	current, err := o.box.drafting().visibleDraft(o.store, identifier)
	if err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if !current.Updated.Equal(draft.Updated) {
		return mailbox.Outgoing{}, unsent(ErrDraftChanged)
	}
	delete(o.guard.retryAt, identifier)
	record := mailbox.Queue(identifier, messageID, current, departs, time.Now())
	composed, err := o.outgoingBytes(mailbox.Outgoing{ID: identifier, Draft: current, MessageID: messageID}, time.Now(), true)
	if err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if err := o.courier.accepts(len(composed.Data)); err != nil {
		return mailbox.Outgoing{}, unsent(err)
	}
	if err := o.store.SaveOutgoing(record); err != nil {
		return mailbox.Outgoing{}, o.rollbackQueue(identifier, err)
	}
	if err := o.store.RemoveDraft(identifier); err != nil {
		return mailbox.Outgoing{}, o.rollbackQueue(identifier, err)
	}
	return record, nil
}

func (o *outbox) rollbackQueue(identifier string, cause error) error {
	if err := o.store.RemoveOutgoing(identifier); err != nil {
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

func (o *outbox) cancelOutgoing(ctx context.Context, identifier string, now time.Time) error {
	if err := o.box.refuseSends(); err != nil {
		return err
	}
	if !mailbox.ValidMessageID(identifier) {
		return unsent(ErrNoOutgoing)
	}
	return o.cancelWith(ctx, identifier, now)
}

func (o *outbox) cancelWith(ctx context.Context, identifier string, now time.Time) error {
	return errors.Join(o.cancelOpen(identifier, now), o.completeReturn(ctx, identifier))
}

func (o *outbox) cancelOpen(identifier string, now time.Time) error {
	return o.guard.mutate([]string{identifier}, func() error {
		record, err := o.store.Outgoing(identifier)
		if err != nil {
			return unsent(err)
		}
		switch {
		case record.State == mailbox.OutgoingReturning:
			return nil
		case record.Cancellable(now):
			if err := o.beginReturn(record, nil); err != nil {
				return unsent(err)
			}
			return nil
		default:
			return unsent(ErrCancelTooLate)
		}
	})
}

func (o *outbox) resolveOutgoing(ctx context.Context, identifier, choice string) error {
	if err := o.box.refuseSends(); err != nil {
		return err
	}
	if !mailbox.ValidMessageID(identifier) {
		return ErrNoOutgoing
	}
	if choice != resolvedSent && choice != resolvedDraft {
		return ErrBadChoice
	}
	return errors.Join(o.resolveWith(identifier, choice), o.completeReturn(ctx, identifier))
}

func (o *outbox) resolveWith(identifier, choice string) error {
	return o.guard.mutate([]string{identifier}, func() error {
		record, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			return o.resolveUnreadable(identifier, choice)
		}
		if err != nil {
			return err
		}
		if !record.Resolvable() {
			return ErrNotUncertain
		}
		if choice == resolvedDraft {
			return o.returnRecord(record, nil)
		}
		return o.resolveSentRecord(identifier)
	})
}

func (o *outbox) resolveUnreadable(identifier, choice string) error {
	if choice != resolvedSent {
		return ErrNotUncertain
	}
	return o.resolveSentRecord(identifier)
}

func (o *outbox) resolveSentRecord(identifier string) error {
	if err := o.store.DiscardDraft(identifier); err != nil {
		return err
	}
	return o.store.RemoveOutgoing(identifier)
}

func (o *outbox) entries() (mailbox.OutgoingListing, error) {
	index, err := o.store.OutgoingIDs()
	if err != nil {
		return mailbox.OutgoingListing{}, err
	}
	entries := make([]mailbox.OutgoingEntry, 0, len(index.IDs)+len(index.Names))
	for _, identifier := range index.IDs {
		record, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			entries = append(entries, mailbox.OutgoingEntry{ID: identifier, State: mailbox.OutgoingUnreadable})
			continue
		}
		if err != nil {
			return mailbox.OutgoingListing{}, err
		}
		entries = append(entries, record.Entry(record.Draft.ExcludedBy(o.exclusions), outgoingAddresses(record)))
	}
	for _, name := range index.Names {
		entries = append(entries, mailbox.OutgoingEntry{ID: strings.TrimSuffix(name, ".json"), State: mailbox.OutgoingUnreadable})
	}
	return mailbox.ListOutgoing(entries), nil
}

func send(probe forgeProbe) func(context.Context, *account, connector.OperationCall) (connector.OperationOutput, error) {
	return func(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
		return box.outbox().queue(ctx, &probe, call, time.Now().Add(mailbox.DepartDelay))
	}
}

func schedule(probe forgeProbe) func(context.Context, *account, connector.OperationCall) (connector.OperationOutput, error) {
	return func(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
		raw, _ := call.Value(paramUntil)
		scheduled, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return connector.OperationOutput{}, unsent(ErrBadSnoozeDate)
		}
		if !scheduled.After(time.Now()) {
			return connector.OperationOutput{}, unsent(ErrScheduleNotFuture)
		}
		return box.outbox().queue(ctx, &probe, call, scheduled.Add(mailbox.DepartDelay))
	}
}

func cancel(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	if err := box.outbox().cancelOutgoing(ctx, identifier, time.Now()); err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func resolve(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	choice, _ := call.Value(paramAs)
	if err := box.outbox().resolveOutgoing(ctx, identifier, choice); err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func listOutbox(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	listing, err := box.outbox().entries()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: listing}, nil
}

func acceptedAlerts(call connector.OperationCall) ([]mailbox.AlertCode, error) {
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

func sendOperations(probe forgeProbe) []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationSend, Help: "mail.op.send", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, send(probe)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationSchedule, Help: "mail.op.schedule", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []connector.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
				{Name: paramUntil, Help: "mail.param.schedule_until", Role: connector.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, schedule(probe)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationCancel, Help: "mail.op.cancel", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params:       []connector.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, cancel),
		connector.NewOperation(connector.OperationSpec{
			Name: operationResolve, Help: "mail.op.resolve", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params: []connector.OperationParam{
				mailboxParam(),
				{Name: paramID, Help: helpDraftID, Role: connector.ParamValue, Required: true},
				{Name: paramAs, Help: "mail.param.as", Role: connector.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, resolve),
		connector.NewOperation(connector.OperationSpec{
			Name: operationOutbox, Help: "mail.op.outbox", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, listOutbox).WithText(shownText(outboxText)),
	}
}
