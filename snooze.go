package mail

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const snoozesFile = "snoozes.json"

type snoozeEntry struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
}

type releaseDecision int

const (
	releaseWait releaseDecision = iota
	releaseNow
	releaseDrop
)

func (l *library) snoozeDates() (map[string]time.Time, error) {
	var entries []snoozeEntry
	found, err := l.ReadJSON(snoozesFile, &entries)
	if err != nil {
		return nil, errors.Join(ErrSnoozesUnreadable, err)
	}
	dates := make(map[string]time.Time, len(entries))
	if !found {
		return dates, nil
	}
	for _, entry := range entries {
		dates[entry.ID] = entry.Until
	}
	return dates, nil
}

func (l *library) saveSnoozes(dates map[string]time.Time) error {
	if len(dates) == 0 {
		return l.RemoveFile(snoozesFile)
	}
	entries := make([]snoozeEntry, 0, len(dates))
	for _, identifier := range slices.Sorted(maps.Keys(dates)) {
		entries = append(entries, snoozeEntry{ID: identifier, Until: dates[identifier]})
	}
	return l.WriteJSON(snoozesFile, entries)
}

func (l *library) withSnoozes(apply func(dates map[string]time.Time)) error {
	dates, err := l.snoozeDates()
	if err != nil {
		return err
	}
	apply(dates)
	return l.saveSnoozes(dates)
}

func (l *library) forgetSnoozes(identifiers ...string) error {
	dates, err := l.snoozeDates()
	if err != nil {
		return err
	}
	changed := false
	for _, identifier := range identifiers {
		if _, waiting := dates[identifier]; waiting {
			delete(dates, identifier)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return l.saveSnoozes(dates)
}

func (l *library) forgetWaiting(identifiers ...string) error {
	err := l.forgetSnoozes(identifiers...)
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	return err
}

func (l *library) dueSnoozes(now time.Time) ([]snoozeEntry, error) {
	dates, err := l.snoozeDates()
	if err != nil {
		return nil, err
	}
	var due []snoozeEntry
	for identifier, until := range dates {
		if !until.After(now) {
			due = append(due, snoozeEntry{ID: identifier, Until: until})
		}
	}
	slices.SortFunc(due, func(a, b snoozeEntry) int { return a.Until.Compare(b.Until) })
	return due, nil
}

func (l *library) releaseDecisionFor(identifier string, now time.Time) (releaseDecision, error) {
	dates, err := l.snoozeDates()
	if err != nil {
		return releaseWait, err
	}
	until, waiting := dates[identifier]
	if !waiting || until.After(now) {
		return releaseWait, nil
	}
	message, err := l.Get(identifier)
	switch {
	case errors.Is(err, mailbox.ErrAbsent):
		return releaseNow, nil
	case isUnreadableStored(err):
		return releaseWait, nil
	case err != nil:
		return releaseWait, err
	}
	if hasAnyLabel(message, gmailTrash, gmailSpam) {
		return releaseDrop, nil
	}
	return releaseNow, nil
}

func hasAnyLabel(message mailbox.Message, labelIDs ...string) bool {
	for _, labelID := range labelIDs {
		if slices.Contains(message.LabelIDs, labelID) {
			return true
		}
	}
	return false
}

func (l *library) dropIndex() error {
	return l.RemoveFile(disk.IndexFile)
}
