package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

// FollowupsFile is the file of the follow-up tracks and their rules.
const FollowupsFile = "followups.json"

// Followups reads the follow-up state; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Followups() (mailbox.FollowState, error) {
	state := mailbox.NewFollowState()
	found, err := s.ReadJSON(FollowupsFile, &state)
	if err != nil {
		return mailbox.NewFollowState(), err
	}
	if !found {
		return mailbox.NewFollowState(), nil
	}
	state.Normalize()
	return state, nil
}

// SaveFollowups replaces the follow-up file with the state.
func (s *Store) SaveFollowups(state mailbox.FollowState) error {
	return s.WriteJSON(FollowupsFile, state)
}
