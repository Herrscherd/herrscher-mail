package disk

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

var errStaleIndex = errors.New("the index does not describe the stored files")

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
	}
	return s.withRoot(func(root *os.Root) error { return checkStamps(root, indexed) }) == nil
}

func checkStamps(root *os.Root, indexed []indexedEntry) error {
	for index := range indexed {
		entry := &indexed[index]
		stamp, err := stampOf(root, entry.Message.ID)
		if err != nil {
			return err
		}
		if stamp.size != entry.Size || stamp.modified != entry.Modified {
			return errStaleIndex
		}
	}
	return nil
}

func stampOf(root *os.Root, identifier string) (fileStamp, error) {
	info, err := root.Stat(filepath.Join(messagesDir, identifier+".json"))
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
	return s.withDir(filepath.Dir(IndexFile), func(root *os.Root) error {
		indexed, err := stampAll(root, s.List())
		if err != nil {
			return err
		}
		return s.replaceJSON(root, IndexFile, indexed)
	})
}

func stampAll(root *os.Root, messages []mailbox.Message) ([]indexedEntry, error) {
	indexed := make([]indexedEntry, 0, len(messages))
	for index := range messages {
		stamp, err := stampOf(root, messages[index].ID)
		if err != nil {
			return nil, err
		}
		indexed = append(indexed, indexedEntry{Message: messages[index], Size: stamp.size, Modified: stamp.modified})
	}
	return indexed, nil
}
