package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const daysFile = "days.json"

// Days reads the summaries of the days; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Days() (mailbox.DaySet, error) {
	var set mailbox.DaySet
	found, err := s.ReadJSON(daysFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveDays replaces the day summaries file with the set, and removes the file when the set is empty.
func (s *Store) SaveDays(set mailbox.DaySet) error {
	if len(set) == 0 {
		return s.RemoveFile(daysFile)
	}
	return s.WriteJSON(daysFile, set)
}
