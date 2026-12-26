package mail

import (
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (l *library) snoozeDates() (mailbox.Reports, error) {
	reports, err := l.Reports()
	if err != nil {
		return nil, errors.Join(ErrSnoozesUnreadable, err)
	}
	return reports, nil
}

func (l *library) withSnoozes(apply func(dates map[string]time.Time)) error {
	dates, err := l.snoozeDates()
	if err != nil {
		return err
	}
	apply(dates)
	return l.SaveReports(dates)
}

func (l *library) forgetSnoozes(identifiers ...string) error {
	dates, err := l.snoozeDates()
	if err != nil {
		return err
	}
	if !dates.Forget(identifiers...) {
		return nil
	}
	return l.SaveReports(dates)
}

func (l *library) forgetWaiting(identifiers ...string) error {
	err := l.forgetSnoozes(identifiers...)
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	return err
}

func (l *library) dueSnoozes(now time.Time) ([]mailbox.Report, error) {
	dates, err := l.snoozeDates()
	if err != nil {
		return nil, err
	}
	return dates.Due(now), nil
}

func (l *library) releaseDecisionFor(identifier string, now time.Time) (mailbox.ReportAction, error) {
	dates, err := l.snoozeDates()
	if err != nil {
		return mailbox.ReportWait, err
	}
	if !dates.IsDue(identifier, now) {
		return mailbox.ReportWait, nil
	}
	message, err := l.Get(identifier)
	switch {
	case errors.Is(err, ErrNoMessage):
		return mailbox.ReportRelease, nil
	case isUnreadableStored(err):
		return mailbox.ReportWait, nil
	case err != nil:
		return mailbox.ReportWait, err
	}
	return mailbox.DueAction(message, gmailTrash, gmailSpam), nil
}

func (l *library) dropIndex() error {
	return l.RemoveFile(disk.IndexFile)
}
