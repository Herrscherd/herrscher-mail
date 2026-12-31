package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const depositsFile = "deposits.json"

// Deposits reads the PDF records of the messages; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Deposits() (mailbox.DepositSet, error) {
	var set mailbox.DepositSet
	found, err := s.ReadJSON(depositsFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveDeposits replaces the PDF records file with the set, and removes the file when the set is empty.
func (s *Store) SaveDeposits(set mailbox.DepositSet) error {
	if len(set) == 0 {
		return s.RemoveFile(depositsFile)
	}
	return s.WriteJSON(depositsFile, set)
}
