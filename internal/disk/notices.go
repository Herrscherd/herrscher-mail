package disk

import (
	"errors"
	"os"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const noticesFile = "notices.json"

// Notices reads the notice state; an absent file or an absent store holds none, an unreadable one is reported and kept as it is.
func (s *Store) Notices() (mailbox.NoticeState, error) {
	var state mailbox.NoticeState
	_, err := s.ReadJSON(noticesFile, &state)
	if errors.Is(err, os.ErrNotExist) {
		return mailbox.NoticeState{}, nil
	}
	if err != nil {
		return mailbox.NoticeState{}, err
	}
	return state, nil
}

// SaveNotices replaces the notice file with the state.
func (s *Store) SaveNotices(state mailbox.NoticeState) error {
	return s.WriteJSON(noticesFile, state)
}
