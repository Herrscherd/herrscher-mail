package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const linksFile = "links.json"

// Links reads the links of the messages; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Links() (mailbox.LinkSet, error) {
	var set mailbox.LinkSet
	found, err := s.ReadJSON(linksFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveLinks replaces the link file with the set, and removes the file when the set is empty.
func (s *Store) SaveLinks(set mailbox.LinkSet) error {
	if len(set) == 0 {
		return s.RemoveFile(linksFile)
	}
	return s.WriteJSON(linksFile, set)
}
