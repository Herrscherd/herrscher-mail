package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	outboxDir        = "outbox"
	departDelay      = 10 * time.Second
	lateAfter        = time.Hour
	sentKeepFor      = 24 * time.Hour
	maxListedEntries = 200
	outboxQueued     = "queued"
	outboxSending    = "sending"
	outboxSent       = "sent"
	outboxUncertain  = "uncertain"
	outboxBlocked    = "blocked"
	outboxUnreadable = "unreadable"
	outboxReturning  = "returning"
	resolvedSent     = "sent"
	resolvedDraft    = "draft"
)

type outboxRecord struct {
	ID        string       `json:"id"`
	State     string       `json:"state"`
	Departs   time.Time    `json:"departs"`
	MessageID string       `json:"message_id"`
	Draft     Draft        `json:"draft"`
	Updated   time.Time    `json:"updated"`
	Notice    *noticeEntry `json:"notice,omitempty"`
}

type outboxEntry struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Departs    time.Time `json:"departs,omitzero"`
	Subject    string    `json:"subject,omitempty"`
	Recipients string    `json:"recipients,omitempty"`
}

type outboxListing struct {
	Entries   []outboxEntry `json:"entries"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
}

func outboxFile(identifier string) string {
	return filepath.Join(outboxDir, identifier+".json")
}

func (l *library) hasRecord(identifier string) (bool, error) {
	return l.fileExists(outboxFile(identifier))
}

func (l *library) loadRecord(identifier string) (outboxRecord, error) {
	var record outboxRecord
	if !mailbox.ValidMessageID(identifier) {
		return record, ErrNoOutgoing
	}
	found, err := l.readJSON(outboxFile(identifier), &record)
	if errors.Is(err, errCorrupt) {
		return record, ErrUnreadableOutbox
	}
	if err != nil {
		return record, err
	}
	if !found {
		return record, ErrNoOutgoing
	}
	return record, nil
}

func (l *library) saveRecord(record outboxRecord) error {
	if err := os.MkdirAll(filepath.Join(l.root, outboxDir), storeDirMode); err != nil {
		return err
	}
	return l.writeJSON(outboxFile(record.ID), record)
}

func (l *library) removeRecord(identifier string) error {
	return l.removeFile(outboxFile(identifier))
}

type recordIndex struct {
	ids   []string
	names []string
}

func (l *library) recordIDs() (recordIndex, error) {
	entries, err := os.ReadDir(filepath.Join(l.root, outboxDir))
	if errors.Is(err, os.ErrNotExist) {
		return recordIndex{}, nil
	}
	if err != nil {
		return recordIndex{}, err
	}
	var index recordIndex
	for _, entry := range entries {
		identifier, isRecord := stripJSON(entry.Name())
		if !isRecord {
			continue
		}
		if mailbox.ValidMessageID(identifier) {
			index.ids = append(index.ids, identifier)
		} else {
			index.names = append(index.names, entry.Name())
		}
	}
	slices.Sort(index.ids)
	return index, nil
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
	draft, err := a.visibleDraft(store, identifier)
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
	var record outboxRecord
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

func (a *account) checkAlerts(ctx context.Context, probe *forgeProbe, call contracts.OperationCall, draft Draft) error {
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
	if pending := unaccepted(draftAlerts(ctx, *probe, draft, own), accepted); len(pending) > 0 {
		return alertsPendingError{codes: pending}
	}
	return nil
}

func (a *account) queueLocked(store *library, identifier string, draft Draft, messageID string, departs time.Time) (outboxRecord, error) {
	if queued, err := store.hasRecord(identifier); err != nil || queued {
		return outboxRecord{}, unsent(errors.Join(err, ifQueued(queued)))
	}
	current, err := a.visibleDraft(store, identifier)
	if err != nil {
		return outboxRecord{}, unsent(err)
	}
	if !current.Updated.Equal(draft.Updated) {
		return outboxRecord{}, unsent(ErrDraftChanged)
	}
	delete(a.guards.of(a.root).retryAt, identifier)
	record := outboxRecord{ID: identifier, State: outboxQueued, Departs: departs, MessageID: messageID, Draft: current, Updated: time.Now().UTC()}
	outgoing, err := a.outgoingBytes(store, outboxRecord{ID: identifier, Draft: current, MessageID: messageID}, time.Now())
	if err != nil {
		return outboxRecord{}, unsent(err)
	}
	if err := sendableSize(len(outgoing)); err != nil {
		return outboxRecord{}, unsent(err)
	}
	if err := store.saveRecord(record); err != nil {
		return outboxRecord{}, rollbackQueue(store, identifier, err)
	}
	if err := store.removeFile(draftFile(identifier)); err != nil {
		return outboxRecord{}, rollbackQueue(store, identifier, err)
	}
	return record, nil
}

func rollbackQueue(store *library, identifier string, cause error) error {
	if err := store.removeRecord(identifier); err != nil {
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

func outboxEntryOf(record outboxRecord) outboxEntry {
	entry := outboxEntry{ID: record.ID, State: record.State, Departs: record.Departs}
	if record.State != outboxBlocked {
		entry.Recipients = joinAddresses(record.Draft.To, record.Draft.Cc, record.Draft.Bcc)
		entry.Subject = record.Draft.Subject
	}
	return entry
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
		record, err := store.loadRecord(identifier)
		if err != nil {
			return unsent(err)
		}
		switch {
		case record.State == outboxReturning:
			return a.finishPending(store, guard, record)
		case record.State == outboxBlocked, record.State == outboxQueued && now.Before(record.Departs):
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
		record, err := store.loadRecord(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			return resolveUnreadable(store, identifier, choice)
		}
		if err != nil {
			return err
		}
		if record.State != outboxUncertain {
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
	if err := removeSentFiles(store, identifier); err != nil {
		return err
	}
	return store.removeRecord(identifier)
}

func (a *account) outboxEntries() (outboxListing, error) {
	store := a.draftStore()
	index, err := store.recordIDs()
	if err != nil {
		return outboxListing{}, err
	}
	entries := make([]outboxEntry, 0, len(index.ids)+len(index.names))
	for _, identifier := range index.ids {
		record, err := store.loadRecord(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			entries = append(entries, outboxEntry{ID: identifier, State: outboxUnreadable})
			continue
		}
		if err != nil {
			return outboxListing{}, err
		}
		if record.Draft.excludedBy(a.exclusions) {
			entries = append(entries, outboxEntry{ID: identifier, State: record.State})
			continue
		}
		entries = append(entries, outboxEntryOf(record))
	}
	for _, name := range index.names {
		entries = append(entries, outboxEntry{ID: strings.TrimSuffix(name, ".json"), State: outboxUnreadable})
	}
	listing := outboxListing{Entries: entries, Total: len(entries)}
	if len(entries) > maxListedEntries {
		listing.Entries = entries[:maxListedEntries]
		listing.Truncated = true
	}
	return listing, nil
}

func send(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		return acc.queue(ctx, &probe, call, time.Now().Add(departDelay))
	}
}

func schedule(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		raw, _ := call.Value(paramUntil)
		scheduled, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return contracts.OperationOutput{}, unsent(ErrBadSnoozeDate)
		}
		if !scheduled.After(time.Now()) {
			return contracts.OperationOutput{}, unsent(ErrScheduleNotFuture)
		}
		return acc.queue(ctx, &probe, call, scheduled.Add(departDelay))
	}
}

func cancel(_ context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	if err := acc.cancelOutgoing(identifier, time.Now()); err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func resolve(_ context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	choice, _ := call.Value(paramAs)
	if err := acc.resolveOutgoing(identifier, choice); err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func outbox(_ context.Context, acc *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	listing, err := acc.outboxEntries()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func acceptedAlerts(call contracts.OperationCall) ([]string, error) {
	raw, given := call.Value(paramAccept)
	if !given || raw == "" {
		return nil, nil
	}
	var accepted []string
	for _, code := range strings.Split(raw, ",") {
		code = strings.TrimSpace(code)
		if !slices.Contains(knownAlertCodes(), code) {
			return nil, ErrBadChoice
		}
		accepted = append(accepted, code)
	}
	return accepted, nil
}

func unaccepted(alerts []alert, accepted []string) []string {
	var pending []string
	for _, item := range alerts {
		if !slices.Contains(accepted, item.Code) && !slices.Contains(pending, item.Code) {
			pending = append(pending, item.Code)
		}
	}
	return pending
}

func knownAlertCodes() []string {
	return []string{alertNoRecipient, alertEmptySubject, alertAttachmentMissing, alertExternalRecipient, alertPrivateRepository, alertUnverifiedRepo, alertOwnUnknown}
}

type alertsPendingError struct {
	codes []string
}

func (e alertsPendingError) Error() string {
	return "the draft raises alerts not accepted: " + strings.Join(e.codes, ", ")
}

func (e alertsPendingError) MessageKey() string {
	return keyAlertsPending
}

func (e alertsPendingError) MessageParams() map[string]any {
	return map[string]any{"codes": strings.Join(e.codes, ", ")}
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
