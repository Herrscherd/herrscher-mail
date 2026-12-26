package disk

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

// NoticesFile is the file of the notices waiting for the operator.
const NoticesFile = "notices.json"

// Notices reads the notice state; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Notices() (mailbox.NoticeState, error) {
	var state mailbox.NoticeState
	_, err := s.ReadJSON(NoticesFile, &state)
	if err != nil {
		return mailbox.NoticeState{}, err
	}
	return state, nil
}

// SaveNotices replaces the notice file with the state.
func (s *Store) SaveNotices(state mailbox.NoticeState) error {
	return s.WriteJSON(NoticesFile, state)
}
