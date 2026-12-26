package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

var errBuildMessage = errors.New("the stored message cannot be built")

func (a *account) departDue(ctx context.Context, store *library, guard *mailboxGuard) error {
	index, err := store.recordIDs()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range index.names {
		errs = append(errs, guard.raise(store, unreadableNotice(name)))
	}
	errs = append(errs, guard.pruneSeen(store, index.names))
	for _, identifier := range index.ids {
		errs = append(errs, a.departOne(ctx, store, guard, identifier))
	}
	return errors.Join(errs...)
}

func (a *account) departOne(ctx context.Context, store *library, guard *mailboxGuard, identifier string) error {
	record, err := store.loadRecord(identifier)
	if errors.Is(err, ErrUnreadableOutbox) {
		return guard.raise(store, unreadableNotice(identifier))
	}
	if err != nil {
		return err
	}
	now := time.Now()
	switch record.State {
	case outboxQueued:
		if now.Before(record.Departs) {
			return nil
		}
		return a.depart(ctx, store, guard, identifier)
	case outboxSending:
		return a.settleStale(store, guard, identifier)
	case outboxReturning:
		return a.completeReturn(store, guard, identifier)
	case outboxSent:
		return a.tidySent(store, guard, record, now)
	}
	return nil
}

func (a *account) depart(ctx context.Context, store *library, guard *mailboxGuard, identifier string) error {
	due, err := a.dueOutgoing(store, guard, identifier, time.Now())
	if err != nil || !due {
		return err
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		return errors.Join(err, guard.mutate([]string{identifier}, func() error {
			guard.deferRetryLocked(identifier, time.Now())
			return nil
		}))
	}
	record, claimed, err := a.claim(store, guard, identifier, time.Now())
	if err != nil || !claimed {
		return err
	}
	raw, err := a.outgoingBytes(store, record, time.Now())
	if err != nil {
		return a.settle(store, guard, record, err)
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	sendErr := a.departureSender(ctx, client, store, record)
	if sendErr == nil {
		sendErr = guard.writeRemote(ctx, func() error {
			return client.sendMessage(ctx, record.Draft.ThreadID, raw)
		})
	}
	return a.settle(store, guard, record, sendErr)
}

func (a *account) departureSender(ctx context.Context, client gmailClient, store *library, record outboxRecord) error {
	own, err := a.sentFromOwn(record.Draft)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	if own {
		return nil
	}
	if err = refreshAliasesWith(ctx, client, store); err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	verified, err := a.senderVerified(record.Draft.From)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	if !verified {
		return errors.Join(errSendRefused, ErrSenderUnverified)
	}
	return nil
}

func (a *account) dueOutgoing(store *library, guard *mailboxGuard, identifier string, now time.Time) (bool, error) {
	due := false
	err := guard.mutate([]string{identifier}, func() error {
		current, err := store.loadRecord(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State != outboxQueued || now.Before(current.Departs) {
			return nil
		}
		if current.Draft.ExcludedBy(a.exclusions) {
			return a.block(store, guard, current)
		}
		if now.Sub(current.Departs) > lateAfter {
			notice := lateNotice(current)
			return a.returnRecord(store, guard, current, &notice)
		}
		if guard.retryWaitsLocked(identifier, now) {
			return nil
		}
		due = true
		return nil
	})
	return due, err
}

func (a *account) claim(store *library, guard *mailboxGuard, identifier string, now time.Time) (outboxRecord, bool, error) {
	var record outboxRecord
	claimed := false
	err := guard.mutate([]string{identifier}, func() error {
		current, err := store.loadRecord(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State != outboxQueued || now.Before(current.Departs) {
			return nil
		}
		if err := store.RemoveFile(draftFile(identifier)); err != nil {
			return err
		}
		queued := current
		current.State = outboxSending
		current.Updated = now.UTC()
		if err := store.saveRecord(current); err != nil {
			return errors.Join(err, store.saveRecord(queued))
		}
		delete(guard.retryAt, identifier)
		record = current
		claimed = true
		return nil
	})
	return record, claimed, err
}

func (a *account) settle(store *library, guard *mailboxGuard, record outboxRecord, sendErr error) error {
	return guard.mutate([]string{record.ID}, func() error {
		now := time.Now().UTC()
		switch {
		case sendErr == nil:
			record.State = outboxSent
			record.Updated = now
			record.Draft = mailbox.Draft{}
			if err := store.saveRecord(record); err != nil {
				return err
			}
			return removeSentFiles(store, record.ID)
		case errors.Is(sendErr, errBuildMessage):
			notice := unbuildableNotice(record)
			return a.returnRecord(store, guard, record, &notice)
		case errors.Is(sendErr, errSendRefused):
			notice := refusedNotice(record)
			return a.returnRecord(store, guard, record, &notice)
		case errors.Is(sendErr, contracts.ErrConnectorUnsent):
			record.State = outboxQueued
			record.Updated = now
			guard.deferRetryLocked(record.ID, now)
			return store.saveRecord(record)
		default:
			record.State = outboxUncertain
			record.Updated = now
			if err := store.saveRecord(record); err != nil {
				return err
			}
			return guard.raise(store, uncertainNotice(record))
		}
	})
}

func (a *account) settleStale(store *library, guard *mailboxGuard, identifier string) error {
	return guard.mutate([]string{identifier}, func() error {
		current, err := store.loadRecord(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State != outboxSending {
			return nil
		}
		current.State = outboxUncertain
		current.Updated = time.Now().UTC()
		if err := store.saveRecord(current); err != nil {
			return err
		}
		return guard.raise(store, uncertainNotice(current))
	})
}

func (a *account) block(store *library, guard *mailboxGuard, record outboxRecord) error {
	record.State = outboxBlocked
	record.Updated = time.Now().UTC()
	if err := store.saveRecord(record); err != nil {
		return err
	}
	return guard.raise(store, blockedNotice(record))
}

func (a *account) tidySent(store *library, guard *mailboxGuard, record outboxRecord, now time.Time) error {
	return guard.mutate([]string{record.ID}, func() error {
		if err := removeSentFiles(store, record.ID); err != nil {
			return err
		}
		if now.Sub(record.Updated) > sentKeepFor {
			return store.removeRecord(record.ID)
		}
		return nil
	})
}

func removeSentFiles(store *library, identifier string) error {
	if err := store.RemoveTree(filepath.Join(store.Root(), draftFilesDir(identifier))); err != nil {
		return err
	}
	return store.RemoveFile(draftFile(identifier))
}

func (a *account) returnRecord(store *library, guard *mailboxGuard, record outboxRecord, notice *mailbox.Notice) error {
	returning, err := a.beginReturn(store, record, notice)
	if err != nil {
		return err
	}
	return a.finishPending(store, guard, returning)
}

func (a *account) beginReturn(store *library, record outboxRecord, notice *mailbox.Notice) (outboxRecord, error) {
	record.State = outboxReturning
	record.Notice = notice
	record.Updated = time.Now().UTC()
	if err := store.saveRecord(record); err != nil {
		stored, loadErr := store.loadRecord(record.ID)
		if loadErr == nil && stored.State == outboxReturning {
			return outboxRecord{}, returnPendingError{cause: err}
		}
		return outboxRecord{}, err
	}
	return record, nil
}

func (a *account) finishPending(store *library, guard *mailboxGuard, record outboxRecord) error {
	if err := a.finishReturn(store, guard, record); err != nil {
		return returnPendingError{cause: err}
	}
	return nil
}

func (a *account) completeReturn(store *library, guard *mailboxGuard, identifier string) error {
	return guard.mutate([]string{identifier}, func() error {
		record, err := store.loadRecord(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if record.State != outboxReturning {
			return nil
		}
		return a.finishPending(store, guard, record)
	})
}

func (a *account) finishReturn(store *library, guard *mailboxGuard, record outboxRecord) error {
	if err := restoreDraft(store, record); err != nil {
		return err
	}
	if record.Notice != nil {
		if err := guard.raise(store, *record.Notice); err != nil {
			return err
		}
	}
	return store.removeRecord(record.ID)
}

func restoreDraft(store *library, record outboxRecord) error {
	present, err := store.FileExists(draftFile(record.ID))
	if err != nil || present {
		return err
	}
	return store.saveDraft(record.Draft)
}

func (a *account) outgoingBytes(store *library, record outboxRecord, sentAt time.Time) ([]byte, error) {
	attachments, err := readAttachments(store, record)
	if err != nil {
		return nil, errors.Join(errSendRefused, errBuildMessage, err)
	}
	message, err := buildOutgoing(record.Draft, attachments, record.MessageID, sentAt, true)
	if err != nil {
		return nil, errors.Join(errSendRefused, errBuildMessage, err)
	}
	return message.Data, nil
}

func readAttachments(store *library, record outboxRecord) ([]mimetext.File, error) {
	attachments := make([]mimetext.File, 0, len(record.Draft.Attachments))
	if len(record.Draft.Attachments) == 0 {
		return attachments, nil
	}
	root, err := os.OpenRoot(filepath.Join(store.Root(), draftFilesDir(record.ID)))
	if err != nil {
		return nil, err
	}
	for _, item := range record.Draft.Attachments {
		data, err := root.ReadFile(item.File)
		if err != nil {
			return nil, errors.Join(err, root.Close())
		}
		attachments = append(attachments, mimetext.File{Name: item.Name, Data: data})
	}
	return attachments, root.Close()
}
