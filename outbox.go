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
)

const (
	outboxDir        = "outbox"
	departDelay      = 10 * time.Second
	lateAfter        = time.Hour
	sentKeepFor      = 24 * time.Hour
	outboxQueued     = "queued"
	outboxSending    = "sending"
	outboxSent       = "sent"
	outboxUncertain  = "uncertain"
	outboxBlocked    = "blocked"
	outboxUnreadable = "unreadable"
	resolvedSent     = "sent"
	resolvedDraft    = "draft"
)

type outboxRecord struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	Departs   time.Time `json:"departs"`
	MessageID string    `json:"message_id"`
	Draft     Draft     `json:"draft"`
	Updated   time.Time `json:"updated"`
}

type outboxEntry struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Departs    time.Time `json:"departs,omitzero"`
	Subject    string    `json:"subject,omitempty"`
	Recipients string    `json:"recipients,omitempty"`
}

type outboxListing struct {
	Entries []outboxEntry `json:"entries"`
}

func outboxFile(identifier string) string {
	return filepath.Join(outboxDir, identifier+".json")
}

func (l *library) hasRecord(identifier string) (bool, error) {
	_, err := os.Stat(filepath.Join(l.root, outboxFile(identifier)))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (l *library) loadRecord(identifier string) (outboxRecord, error) {
	var record outboxRecord
	if !validMessageID(identifier) {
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
		if validMessageID(identifier) {
			index.ids = append(index.ids, identifier)
		} else {
			index.names = append(index.names, entry.Name())
		}
	}
	slices.Sort(index.ids)
	return index, nil
}

func (a *account) queue(ctx context.Context, probe *forgeProbe, call contracts.OperationCall, departs time.Time) (contracts.OperationOutput, error) {
	if err := requireDraftsFolder(call); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	identifier, _ := call.Value(paramID)
	if !validMessageID(identifier) {
		return contracts.OperationOutput{}, unsent(ErrNoDraft)
	}
	store := draftStore(a.root)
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
	err = a.guards.of(a.root).mutate([]string{identifier}, func() error {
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
		return outboxRecord{}, unsent(errors.Join(err, store.removeRecord(identifier)))
	}
	if err := store.removeFile(draftFile(identifier)); err != nil {
		return outboxRecord{}, errors.Join(err, store.removeRecord(identifier))
	}
	return record, nil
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

func (a *account) cancelOutgoing(identifier string) error {
	if !validMessageID(identifier) {
		return ErrNoOutgoing
	}
	store := draftStore(a.root)
	return a.guards.of(a.root).mutate([]string{identifier}, func() error {
		record, err := store.loadRecord(identifier)
		if err != nil {
			return err
		}
		switch {
		case record.State == outboxQueued && time.Now().Before(record.Departs), record.State == outboxBlocked:
			if err := store.saveDraft(record.Draft); err != nil {
				return err
			}
			return store.removeRecord(identifier)
		default:
			return ErrCancelTooLate
		}
	})
}

func (a *account) resolveOutgoing(identifier, choice string) error {
	if !validMessageID(identifier) {
		return ErrNoOutgoing
	}
	if choice != resolvedSent && choice != resolvedDraft {
		return ErrBadChoice
	}
	store := draftStore(a.root)
	return a.guards.of(a.root).mutate([]string{identifier}, func() error {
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
			if err := store.saveDraft(record.Draft); err != nil {
				return err
			}
			return store.removeRecord(identifier)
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
	if err := store.removeTree(filepath.Join(store.root, draftFilesDir(identifier))); err != nil {
		return err
	}
	return store.removeRecord(identifier)
}

func (a *account) outboxEntries() ([]outboxEntry, error) {
	store := draftStore(a.root)
	index, err := store.recordIDs()
	if err != nil {
		return nil, err
	}
	entries := make([]outboxEntry, 0, len(index.ids)+len(index.names))
	for _, identifier := range index.ids {
		record, err := store.loadRecord(identifier)
		if errors.Is(err, ErrUnreadableOutbox) {
			entries = append(entries, outboxEntry{ID: identifier, State: outboxUnreadable})
			continue
		}
		if err != nil {
			return nil, err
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
	return entries, nil
}

func send(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		return mailbox.queue(ctx, &probe, call, time.Now().Add(departDelay))
	}
}

func schedule(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		raw, _ := call.Value(paramUntil)
		scheduled, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return contracts.OperationOutput{}, unsent(ErrBadSnoozeDate)
		}
		if !scheduled.After(time.Now()) {
			return contracts.OperationOutput{}, unsent(ErrScheduleNotFuture)
		}
		return mailbox.queue(ctx, &probe, call, scheduled.Add(departDelay))
	}
}

func cancel(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	if err := mailbox.cancelOutgoing(identifier); err != nil {
		return contracts.OperationOutput{}, unsent(err)
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func resolve(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	choice, _ := call.Value(paramAs)
	if err := mailbox.resolveOutgoing(identifier, choice); err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: 1}}, nil
}

func outbox(_ context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	entries, err := mailbox.outboxEntries()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: outboxListing{Entries: entries}}, nil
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
