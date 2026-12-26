package disk

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type indexedEntry struct {
	Message  mailbox.Message `json:"message"`
	Size     int64           `json:"size"`
	Modified int64           `json:"modified"`
}

type fileStamp struct {
	size     int64
	modified int64
}

func (s *Store) indexMatches(indexed []indexedEntry, names []string) bool {
	if len(indexed) != len(names) {
		return false
	}
	stored := make(map[string]bool, len(names))
	for _, identifier := range names {
		stored[identifier] = true
	}
	for index := range indexed {
		entry := &indexed[index]
		if !stored[entry.Message.ID] {
			return false
		}
		stamp, err := s.stamp(entry.Message.ID)
		if err != nil || stamp.size != entry.Size || stamp.modified != entry.Modified {
			return false
		}
	}
	return true
}

func (s *Store) stamp(identifier string) (fileStamp, error) {
	info, err := os.Stat(filepath.Join(s.root, MessagesDir, identifier+".json"))
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{size: info.Size(), modified: info.ModTime().UnixNano()}, nil
}

func (s *Store) fill(indexed []indexedEntry) {
	for index := range indexed {
		entry := &indexed[index]
		s.entries[entry.Message.ID] = entry.Message
	}
}

func (s *Store) rebuild(names []string) error {
	for _, identifier := range names {
		message, err := s.Load(identifier)
		switch {
		case errors.Is(err, mailbox.ErrAbsent):
			continue
		case errors.Is(err, ErrCorrupt):
			s.broken[identifier] = true
		case err != nil:
			return err
		default:
			s.entries[identifier] = message.Indexed()
		}
	}
	return nil
}

// Flush writes the index of the indexed messages.
func (s *Store) Flush() error {
	messages := s.List()
	indexed := make([]indexedEntry, 0, len(messages))
	for index := range messages {
		stamp, err := s.stamp(messages[index].ID)
		if err != nil {
			return err
		}
		indexed = append(indexed, indexedEntry{Message: messages[index], Size: stamp.size, Modified: stamp.modified})
	}
	return s.WriteJSON(IndexFile, indexed)
}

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
	_, err := s.ReadJSON(HorizonFile, &stamp)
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
	return s.WriteJSON(HorizonFile, date)
}
