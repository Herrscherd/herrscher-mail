package mail

import (
	"maps"
	"slices"
	"time"
)

const snoozesFile = "snoozes.json"

type snoozeEntry struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
}

func (l *library) loadSnoozes() {
	var entries []snoozeEntry
	found, err := l.readJSON(snoozesFile, &entries)
	if err != nil {
		l.snoozeErr = ErrSnoozesUnreadable
		return
	}
	if !found {
		return
	}
	for _, entry := range entries {
		l.snoozes[entry.ID] = entry.Until
	}
}

func (l *library) persistSnoozes() error {
	entries := make([]snoozeEntry, 0, len(l.snoozes))
	for _, identifier := range slices.Sorted(maps.Keys(l.snoozes)) {
		entries = append(entries, snoozeEntry{ID: identifier, Until: l.snoozes[identifier]})
	}
	return l.writeJSON(snoozesFile, entries)
}

func (l *library) setSnooze(identifier string, until time.Time) error {
	if l.snoozeErr != nil {
		return l.snoozeErr
	}
	l.snoozes[identifier] = until
	return l.persistSnoozes()
}

func (l *library) forgetSnooze(identifier string) error {
	if l.snoozeErr != nil {
		return l.snoozeErr
	}
	if _, waiting := l.snoozes[identifier]; !waiting {
		return nil
	}
	delete(l.snoozes, identifier)
	return l.persistSnoozes()
}

func (l *library) dueSnoozes(now time.Time) ([]snoozeEntry, error) {
	if l.snoozeErr != nil {
		return nil, l.snoozeErr
	}
	var due []snoozeEntry
	for identifier, until := range l.snoozes {
		if !until.After(now) {
			due = append(due, snoozeEntry{ID: identifier, Until: until})
		}
	}
	slices.SortFunc(due, func(a, b snoozeEntry) int { return a.Until.Compare(b.Until) })
	return due, nil
}

func (l *library) dropIndex() error {
	return l.removeFile(indexFile)
}
