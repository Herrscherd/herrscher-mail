package disk

import (
	"maps"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

// ReportsFile is the file of the waiting messages and the dates they return.
const ReportsFile = "snoozes.json"

type reportRecord struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
}

// Reports reads the waiting messages with their dates; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Reports() (mailbox.Reports, error) {
	var records []reportRecord
	if _, err := s.ReadJSON(ReportsFile, &records); err != nil {
		return nil, err
	}
	reports := make(mailbox.Reports, len(records))
	for index := range records {
		reports[records[index].ID] = records[index].Until
	}
	return reports, nil
}

// SaveReports replaces the file with the waiting messages in identifier order, and removes it when none waits.
func (s *Store) SaveReports(reports mailbox.Reports) error {
	if len(reports) == 0 {
		return s.RemoveFile(ReportsFile)
	}
	records := make([]reportRecord, 0, len(reports))
	for _, identifier := range slices.Sorted(maps.Keys(reports)) {
		records = append(records, reportRecord{ID: identifier, Until: reports[identifier]})
	}
	return s.WriteJSON(ReportsFile, records)
}
