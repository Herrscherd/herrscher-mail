package mail

import (
	"errors"
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const keyDaysUnreadable = "mail.error.days_unreadable"

// ErrDaysUnreadable reports a file of day summaries that cannot be read, which is never rebuilt.
var ErrDaysUnreadable = &messageError{text: "the file of day summaries cannot be read: it is kept as it is", key: keyDaysUnreadable}

func (l *library) Days() (mailbox.DaySet, error) {
	set, err := l.Store.Days()
	if err != nil {
		return nil, errors.Join(ErrDaysUnreadable, err)
	}
	return set, nil
}

func storeDay(lib *library, summary mailbox.DaySummary) error {
	set, err := lib.Days()
	if err != nil {
		return err
	}
	kept := set.Put(summary).Keep(func(other mailbox.DaySummary) bool {
		return slices.ContainsFunc(other.Covered, lib.Has)
	}).Newest(mailbox.MaxDaySummaries)
	return lib.SaveDays(kept)
}

func (a *account) eraseExcludedDays(lib *library) error {
	set, err := lib.Days()
	if err != nil {
		return err
	}
	kept := set.Keep(func(summary mailbox.DaySummary) bool { return !summary.ExcludedBy(a.exclusions) })
	if len(kept) == len(set) {
		return nil
	}
	return lib.SaveDays(kept)
}
