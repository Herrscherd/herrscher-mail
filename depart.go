package mail

import (
	"context"
	"errors"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

var errBuildMessage = errors.New("the stored message cannot be built")

func (o *outbox) departDue(ctx context.Context) error {
	index, err := o.store.OutgoingIDs()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range index.Names {
		errs = append(errs, o.guard.raise(o.store, unreadableNotice(name)))
	}
	errs = append(errs, o.guard.pruneSeen(o.store, index.Names))
	for _, identifier := range index.IDs {
		errs = append(errs, o.departOne(ctx, identifier))
	}
	return errors.Join(errs...)
}

func (o *outbox) departOne(ctx context.Context, identifier string) error {
	record, err := o.store.Outgoing(identifier)
	if errors.Is(err, ErrUnreadableOutbox) {
		return o.guard.raise(o.store, unreadableNotice(identifier))
	}
	if err != nil {
		return err
	}
	now := time.Now()
	switch record.Next(now) {
	case mailbox.StepDepart:
		return o.depart(ctx, identifier)
	case mailbox.StepSettleStale:
		return o.settleStale(identifier)
	case mailbox.StepFinishReturn:
		return o.completeReturn(identifier)
	case mailbox.StepTidy:
		return o.tidySent(record, now)
	case mailbox.StepWait:
	}
	return nil
}

func (o *outbox) depart(ctx context.Context, identifier string) error {
	due, err := o.dueOutgoing(identifier, time.Now())
	if err != nil || !due {
		return err
	}
	token, err := o.identity.accessToken(ctx)
	if err != nil {
		return errors.Join(err, o.guard.mutate([]string{identifier}, func() error {
			o.guard.deferRetryLocked(identifier, time.Now())
			return nil
		}))
	}
	record, claimed, err := o.claim(identifier, time.Now())
	if err != nil || !claimed {
		return err
	}
	raw, err := o.outgoingBytes(record, time.Now())
	if err != nil {
		return o.settle(record, err)
	}
	client := newRemote(o.identity.api, o.identity.http, token, o.identity.backoff)
	sendErr := o.departureSender(ctx, client, record)
	if sendErr == nil {
		sendErr = o.guard.writeRemote(ctx, func() error {
			return client.SendMessage(ctx, record.Draft.ThreadID, raw)
		})
	}
	return o.settle(record, sendErr)
}

func (o *outbox) departureSender(ctx context.Context, client remote, record mailbox.Outgoing) error {
	own, err := o.identity.sentFromOwn(record.Draft)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	if own {
		return nil
	}
	if err = refreshAliasesWith(ctx, client, o.store); err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	verified, err := o.identity.senderVerified(record.Draft.From)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	if !verified {
		return errors.Join(gmail.ErrSendRefused, ErrSenderUnverified)
	}
	return nil
}

func (o *outbox) dueOutgoing(identifier string, now time.Time) (bool, error) {
	due := false
	err := o.guard.mutate([]string{identifier}, func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		switch current.Departure(now, current.Draft.ExcludedBy(o.exclusions), o.guard.retryWaitsLocked(identifier, now)) {
		case mailbox.DepartureBlock:
			return o.block(current)
		case mailbox.DepartureReturnLate:
			notice := lateNotice(current)
			return o.returnRecord(current, &notice)
		case mailbox.DepartureSend:
			due = true
		case mailbox.DepartureHold:
		}
		return nil
	})
	return due, err
}

func (o *outbox) claim(identifier string, now time.Time) (mailbox.Outgoing, bool, error) {
	var record mailbox.Outgoing
	claimed := false
	err := o.guard.mutate([]string{identifier}, func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Next(now) != mailbox.StepDepart {
			return nil
		}
		if err := o.store.RemoveDraft(identifier); err != nil {
			return err
		}
		queued := current
		current = current.Claim(now)
		if err := o.store.SaveOutgoing(current); err != nil {
			return errors.Join(err, o.store.SaveOutgoing(queued))
		}
		delete(o.guard.retryAt, identifier)
		record = current
		claimed = true
		return nil
	})
	return record, claimed, err
}

func (o *outbox) settle(record mailbox.Outgoing, sendErr error) error {
	return o.guard.mutate([]string{record.ID}, func() error {
		now := time.Now().UTC()
		switch {
		case sendErr == nil:
			if err := o.store.SaveOutgoing(record.MarkSent(now)); err != nil {
				return err
			}
			return o.store.DiscardDraft(record.ID)
		case errors.Is(sendErr, errBuildMessage):
			notice := unbuildableNotice(record)
			return o.returnRecord(record, &notice)
		case errors.Is(sendErr, gmail.ErrSendRefused):
			notice := refusedNotice(record)
			return o.returnRecord(record, &notice)
		case errors.Is(sendErr, contracts.ErrConnectorUnsent):
			o.guard.deferRetryLocked(record.ID, now)
			return o.store.SaveOutgoing(record.Requeue(now))
		default:
			if err := o.store.SaveOutgoing(record.MarkUncertain(now)); err != nil {
				return err
			}
			return o.guard.raise(o.store, uncertainNotice(record))
		}
	})
}

func (o *outbox) settleStale(identifier string) error {
	return o.guard.mutate([]string{identifier}, func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if current.Next(now) != mailbox.StepSettleStale {
			return nil
		}
		current = current.MarkUncertain(now)
		if err := o.store.SaveOutgoing(current); err != nil {
			return err
		}
		return o.guard.raise(o.store, uncertainNotice(current))
	})
}

func (o *outbox) block(record mailbox.Outgoing) error {
	record = record.MarkBlocked(time.Now())
	if err := o.store.SaveOutgoing(record); err != nil {
		return err
	}
	return o.guard.raise(o.store, blockedNotice(record))
}

func (o *outbox) tidySent(record mailbox.Outgoing, now time.Time) error {
	return o.guard.mutate([]string{record.ID}, func() error {
		if err := o.store.DiscardDraft(record.ID); err != nil {
			return err
		}
		if record.Expired(now) {
			return o.store.RemoveOutgoing(record.ID)
		}
		return nil
	})
}

func (o *outbox) returnRecord(record mailbox.Outgoing, notice *mailbox.Notice) error {
	returning, err := o.beginReturn(record, notice)
	if err != nil {
		return err
	}
	return o.finishPending(returning)
}

func (o *outbox) beginReturn(record mailbox.Outgoing, notice *mailbox.Notice) (mailbox.Outgoing, error) {
	returning := record.Return(notice, time.Now())
	if err := o.store.SaveOutgoing(returning); err != nil {
		stored, loadErr := o.store.Outgoing(record.ID)
		if loadErr == nil && stored.State == mailbox.OutgoingReturning {
			return mailbox.Outgoing{}, returnPendingError{cause: err}
		}
		return mailbox.Outgoing{}, err
	}
	return returning, nil
}

func (o *outbox) finishPending(record mailbox.Outgoing) error {
	if err := o.finishReturn(record); err != nil {
		return returnPendingError{cause: err}
	}
	return nil
}

func (o *outbox) completeReturn(identifier string) error {
	return o.guard.mutate([]string{identifier}, func() error {
		record, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if record.State != mailbox.OutgoingReturning {
			return nil
		}
		return o.finishPending(record)
	})
}

func (o *outbox) finishReturn(record mailbox.Outgoing) error {
	if err := o.restoreDraft(record); err != nil {
		return err
	}
	if record.Notice != nil {
		if err := o.guard.raise(o.store, *record.Notice); err != nil {
			return err
		}
	}
	return o.store.RemoveOutgoing(record.ID)
}

func (o *outbox) restoreDraft(record mailbox.Outgoing) error {
	present, err := o.store.HasDraft(record.ID)
	if err != nil || present {
		return err
	}
	return o.store.SaveDraft(record.Draft)
}

func (o *outbox) outgoingBytes(record mailbox.Outgoing, sentAt time.Time) ([]byte, error) {
	attachments, err := o.store.ReadAttachments(record.ID, record.Draft.Attachments)
	if err != nil {
		return nil, errors.Join(gmail.ErrSendRefused, errBuildMessage, err)
	}
	message, err := buildOutgoing(record.Draft, attachments, record.MessageID, sentAt, true)
	if err != nil {
		return nil, errors.Join(gmail.ErrSendRefused, errBuildMessage, err)
	}
	return message.Data, nil
}
