package disk

import (
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

// Labels reads the labels file, an unreadable file reads as none.
func (s *Store) Labels() ([]mailbox.Label, error) {
	var labels []mailbox.Label
	_, err := s.ReadJSON(LabelsFile, &labels)
	if errors.Is(err, ErrCorrupt) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return labels, nil
}

// Horizon reads the date before which messages were evicted.
func (s *Store) Horizon() (time.Time, error) {
	var stamp time.Time
	_, err := s.ReadJSON(horizonFile, &stamp)
	return stamp, err
}

// RaiseHorizon moves the horizon forward to date, never backward.
func (s *Store) RaiseHorizon(date time.Time) error {
	current, err := s.Horizon()
	if err != nil {
		return err
	}
	if !date.After(current) {
		return nil
	}
	return s.WriteJSON(horizonFile, date)
}
