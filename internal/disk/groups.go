package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

const groupsFile = "groups.json"

// Members reads the members of the groups; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Members() (mailbox.MemberSet, error) {
	var set mailbox.MemberSet
	found, err := s.ReadJSON(groupsFile, &set)
	if err != nil || !found {
		return nil, err
	}
	return set, nil
}

// SaveMembers replaces the groups file with the set, and removes the file when the set is empty.
func (s *Store) SaveMembers(set mailbox.MemberSet) error {
	if len(set) == 0 {
		return s.RemoveFile(groupsFile)
	}
	return s.WriteJSON(groupsFile, set)
}
