package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const triageFile = "triage.json"

// Triage reads the decisions on received messages; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Triage() (mailbox.TriageSet, error) {
	var set mailbox.TriageSet
	found, err := s.ReadJSON(triageFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveTriage replaces the decisions file with the set, and removes the file when the set is empty.
func (s *Store) SaveTriage(set mailbox.TriageSet) error {
	if len(set) == 0 {
		return s.RemoveFile(triageFile)
	}
	return s.WriteJSON(triageFile, set)
}
