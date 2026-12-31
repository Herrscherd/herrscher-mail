package mail

import (
	"context"
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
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
		return errors.Join(o.settleStale(identifier), o.completeReturn(ctx, identifier))
	case mailbox.StepFinishReturn:
		return o.completeReturn(ctx, identifier)
	case mailbox.StepTidy:
		return o.tidySent(record, now)
	case mailbox.StepWait:
		if record.State == mailbox.OutgoingBlocked {
			o.takeBack(ctx, record)
		}
	}
	return nil
}

func (o *outbox) depart(ctx context.Context, identifier string) error {
	return errors.Join(o.departWaiting(ctx, identifier), o.releaseBlocked(ctx, identifier), o.completeReturn(ctx, identifier))
}

func (o *outbox) departWaiting(ctx context.Context, identifier string) error {
	due, err := o.dueOutgoing(identifier, time.Now())
	if err != nil || !due {
		return err
	}
	link, err := o.courier.dial(ctx)
	if err != nil {
		return errors.Join(err, o.guard.mutate([]string{identifier}, func() error {
			o.guard.deferRetryLocked(identifier, time.Now())
			return nil
		}))
	}
	defer link.close()
	record, claimed, err := o.claim(identifier, time.Now())
	if err != nil || !claimed {
		return err
	}
	if record.HasLinks() {
		record, err = o.driveLinks(ctx, record)
		if err != nil {
			return o.settle(record, err)
		}
	}
	composed, err := o.outgoingBytes(record, time.Now(), link.carriesBcc())
	if err != nil {
		return o.settle(record, err)
	}
	sendErr := o.departureSender(ctx, link, record)
	if sendErr == nil {
		sendErr = o.guard.writeRemote(ctx, func() error {
			return link.send(ctx, outgoingMail{threadID: record.Draft.ThreadID, from: record.Draft.From, recipients: composed.Envelope, raw: composed.Data})
		})
	}
	if sendErr != nil {
		return o.settle(record, sendErr)
	}
	copyPending := link.needsSentCopy()
	settleErr := o.markSent(record, copyPending)
	keepErr := o.guard.writeRemote(ctx, func() error {
		return link.keep(ctx, record.MessageID, composed.Data)
	})
	if keepErr != nil {
		return errors.Join(settleErr, o.reportCopy(record, copyPending))
	}
	if !copyPending {
		return settleErr
	}
	return errors.Join(settleErr, o.confirmCopy(record.ID))
}

func (o *outbox) reportCopy(record mailbox.Outgoing, copyPending bool) error {
	if err := o.guard.raise(o.store, copyNotice(record)); err != nil {
		return err
	}
	if !copyPending {
		return nil
	}
	return o.confirmCopy(record.ID)
}

func (o *outbox) departureSender(ctx context.Context, link transport, record mailbox.Outgoing) error {
	own, err := o.box.sentFromOwn(record.Draft)
	if err != nil {
		return errors.Join(connector.ErrUnsent, err)
	}
	if own {
		return nil
	}
	if err = o.box.provider.refreshSenders(ctx, link, o.store); err != nil {
		return errors.Join(connector.ErrUnsent, err)
	}
	verified, err := o.box.senderVerified(record.Draft.From)
	if err != nil {
		return errors.Join(connector.ErrUnsent, err)
	}
	if !verified {
		return errors.Join(errSendRefused, ErrSenderUnverified)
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

func (o *outbox) markSent(record mailbox.Outgoing, copyPending bool) error {
	return o.guard.mutate([]string{record.ID}, func() error {
		if err := o.store.SaveOutgoing(record.MarkSent(time.Now().UTC(), copyPending)); err != nil {
			return err
		}
		return o.store.DiscardDraft(record.ID)
	})
}

func (o *outbox) confirmCopy(identifier string) error {
	return o.guard.mutate([]string{identifier}, func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if !current.CopyWaits() {
			return nil
		}
		return o.store.SaveOutgoing(current.CopyKept())
	})
}

func (o *outbox) settle(record mailbox.Outgoing, sendErr error) error {
	return o.guard.mutate([]string{record.ID}, func() error {
		now := time.Now().UTC()
		var failure *linkFailureError
		switch {
		case errors.As(sendErr, &failure):
			notice := linkNotice(record, failure)
			return o.returnRecord(record, &notice)
		case errors.Is(sendErr, errBuildMessage):
			notice := unbuildableNotice(record)
			return o.returnRecord(record, &notice)
		case errors.Is(sendErr, errSendRefused):
			notice := refusedNotice(record)
			return o.returnRecord(record, &notice)
		case errors.Is(sendErr, connector.ErrUnsent):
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
		if current.StaleOutcome() == mailbox.StaleReturned {
			notice := linkNotice(current, &linkFailureError{name: current.OpenLinkName(), unknown: true})
			return o.returnRecord(current, &notice)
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
		current, err := o.store.Outgoing(record.ID)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		current, err = o.reportWaitingCopy(current)
		if err != nil {
			return err
		}
		if current.Expired(now) {
			return o.store.RemoveOutgoing(current.ID)
		}
		return nil
	})
}

func (o *outbox) reportWaitingCopy(current mailbox.Outgoing) (mailbox.Outgoing, error) {
	if !current.CopyWaits() {
		return current, nil
	}
	if err := o.guard.raise(o.store, copyNotice(current)); err != nil {
		return current, err
	}
	kept := current.CopyKept()
	return kept, o.store.SaveOutgoing(kept)
}

func (o *outbox) returnRecord(record mailbox.Outgoing, notice *mailbox.Notice) error {
	return o.beginReturn(record, notice)
}

func (o *outbox) beginReturn(record mailbox.Outgoing, notice *mailbox.Notice) error {
	returning := record.Return(notice, time.Now())
	if err := o.store.SaveOutgoing(returning); err != nil {
		stored, loadErr := o.store.Outgoing(record.ID)
		if loadErr == nil && stored.State == mailbox.OutgoingReturning {
			return returnPendingError{cause: err}
		}
		return err
	}
	return nil
}

func (o *outbox) finishPending(record mailbox.Outgoing) error {
	if err := o.finishReturn(record); err != nil {
		return returnPendingError{cause: err}
	}
	return nil
}

func (o *outbox) completeReturn(ctx context.Context, identifier string) error {
	record, returning, err := o.recordIn(identifier, mailbox.OutgoingReturning)
	if err != nil || !returning {
		return err
	}
	releaseErr := o.releaseAccess(ctx, record)
	finishErr := o.guard.mutate([]string{identifier}, func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State != mailbox.OutgoingReturning {
			return nil
		}
		return o.finishPending(current)
	})
	return errors.Join(releaseErr, finishErr)
}

func (o *outbox) releaseBlocked(ctx context.Context, identifier string) error {
	record, blocked, err := o.recordIn(identifier, mailbox.OutgoingBlocked)
	if err != nil || !blocked {
		return err
	}
	return o.releaseAccess(ctx, record)
}

func (o *outbox) recordIn(identifier string, state mailbox.OutgoingState) (mailbox.Outgoing, bool, error) {
	var record mailbox.Outgoing
	found := false
	err := o.guard.hold(func() error {
		current, err := o.store.Outgoing(identifier)
		if errors.Is(err, ErrNoOutgoing) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.State == state {
			record, found = current, true
		}
		return nil
	})
	return record, found, err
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

func (o *outbox) outgoingBytes(record mailbox.Outgoing, sentAt time.Time, withBcc bool) (mimetext.Composed, error) {
	attachments, err := o.store.ReadAttachments(record.ID, fileAttachments(record.Draft.Attachments))
	if err != nil {
		return mimetext.Composed{}, errors.Join(errSendRefused, errBuildMessage, err)
	}
	draft := record.Draft
	draft.Body = mailbox.AppendLinks(draft.Body, record.LinkLines())
	message, err := buildOutgoing(draft, attachments, record.MessageID, sentAt, withBcc)
	if err != nil {
		return mimetext.Composed{}, errors.Join(errSendRefused, errBuildMessage, err)
	}
	return message, nil
}
