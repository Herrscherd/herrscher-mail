package mail

import (
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (l *library) Snoozes() (mailbox.Snoozes, error) {
	snoozes, err := l.Store.Snoozes()
	if err != nil {
		return nil, errors.Join(ErrSnoozesUnreadable, err)
	}
	return snoozes, nil
}

func (l *library) withSnoozes(apply func(dates mailbox.Snoozes)) error {
	dates, err := l.Snoozes()
	if err != nil {
		return err
	}
	apply(dates)
	return l.SaveSnoozes(dates)
}

func (l *library) forgetSnoozes(identifiers ...string) error {
	dates, err := l.Snoozes()
	if err != nil {
		return err
	}
	if !dates.Forget(identifiers...) {
		return nil
	}
	return l.SaveSnoozes(dates)
}

func (l *library) forgetWaiting(identifiers ...string) error {
	err := l.forgetSnoozes(identifiers...)
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	return err
}

func (l *library) dueSnoozes(now time.Time) ([]mailbox.Snooze, error) {
	dates, err := l.Snoozes()
	if err != nil {
		return nil, err
	}
	return dates.Due(now), nil
}

func (l *library) releaseDecisionFor(identifier string, now time.Time) (mailbox.SnoozeAction, error) {
	dates, err := l.Snoozes()
	if err != nil {
		return mailbox.SnoozeWait, err
	}
	if !dates.IsDue(identifier, now) {
		return mailbox.SnoozeWait, nil
	}
	message, err := l.Get(identifier)
	switch {
	case errors.Is(err, ErrNoMessage):
		return mailbox.SnoozeRelease, nil
	case isUnreadableStored(err):
		return mailbox.SnoozeWait, nil
	case err != nil:
		return mailbox.SnoozeWait, err
	}
	return mailbox.DueAction(message, gmailTrash, gmailSpam), nil
}

func (l *library) dropIndex() error {
	return l.RemoveFile(disk.IndexFile)
}
