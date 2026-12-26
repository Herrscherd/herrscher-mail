package disk

import (
	"maps"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

// SnoozesFile is the file of the waiting messages and the dates they return.
const SnoozesFile = "snoozes.json"

type snoozeRecord struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
}

// Snoozes reads the waiting messages with their dates; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Snoozes() (mailbox.Snoozes, error) {
	var records []snoozeRecord
	if _, err := s.ReadJSON(SnoozesFile, &records); err != nil {
		return nil, err
	}
	snoozes := make(mailbox.Snoozes, len(records))
	for index := range records {
		snoozes[records[index].ID] = records[index].Until
	}
	return snoozes, nil
}

// SaveSnoozes replaces the file with the waiting messages in identifier order, and removes it when none waits.
func (s *Store) SaveSnoozes(snoozes mailbox.Snoozes) error {
	if len(snoozes) == 0 {
		return s.RemoveFile(SnoozesFile)
	}
	records := make([]snoozeRecord, 0, len(snoozes))
	for _, identifier := range slices.Sorted(maps.Keys(snoozes)) {
		records = append(records, snoozeRecord{ID: identifier, Until: snoozes[identifier]})
	}
	return s.WriteJSON(SnoozesFile, records)
}
