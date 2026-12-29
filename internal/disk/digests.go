package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const digestsFile = "digests.json"

// Digests reads the summaries of the threads; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Digests() (mailbox.DigestSet, error) {
	var set mailbox.DigestSet
	found, err := s.ReadJSON(digestsFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveDigests replaces the summary file with the set, and removes the file when the set is empty.
func (s *Store) SaveDigests(set mailbox.DigestSet) error {
	if len(set) == 0 {
		return s.RemoveFile(digestsFile)
	}
	return s.WriteJSON(digestsFile, set)
}
