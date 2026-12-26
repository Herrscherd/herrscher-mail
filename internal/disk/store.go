package disk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

// Names of the files and directories of the store, relative to its root.
const (
	MessagesDir = "messages"
	LabelsFile  = "labels.json"
	IndexFile   = "index.json"
	HorizonFile = "rules_horizon.json"
)

// Store is the message store of one account, kept as JSON files.
type Store struct {
	root    string
	entries map[string]mailbox.Message
	broken  map[string]bool
	files   Files
}

var _ mailbox.Store = (*Store)(nil)

// New returns an empty store on root, with the given file operations.
func New(root string, files Files) *Store {
	return &Store{root: root, entries: make(map[string]mailbox.Message), broken: make(map[string]bool), files: files}
}

// Open loads the store on root, rebuilding its index when it is missing or stale.
func Open(root string, files Files) (*Store, error) {
	store := New(root, files)
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return store, nil
	} else if err != nil {
		return nil, err
	}
	names, err := store.storedIDs()
	if err != nil {
		return nil, err
	}
	var indexed []indexedEntry
	found, err := store.ReadJSON(IndexFile, &indexed)
	if err != nil && !errors.Is(err, ErrCorrupt) {
		return nil, err
	}
	if found && err == nil && store.indexMatches(indexed, names) {
		store.fill(indexed)
		return store, nil
	}
	if err := store.rebuild(names); err != nil {
		return nil, err
	}
	return store, nil
}

// Root returns the directory of the store.
func (s *Store) Root() string {
	return s.root
}

// Prepare creates the messages directory and drops the index so that it is rebuilt.
func (s *Store) Prepare() error {
	if err := os.MkdirAll(filepath.Join(s.root, MessagesDir), DirMode); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(s.root, IndexFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Get returns the message, or reports it unreadable when its file is corrupt.
func (s *Store) Get(identifier string) (mailbox.Message, error) {
	message, err := s.Load(identifier)
	if errors.Is(err, ErrCorrupt) {
		return mailbox.Message{}, &mailbox.UnreadableError{ID: identifier}
	}
	return message, err
}

// Load reads a message file, without the unreadable report.
func (s *Store) Load(identifier string) (mailbox.Message, error) {
	var message mailbox.Message
	if !mailbox.ValidMessageID(identifier) {
		return message, mailbox.ErrAbsent
	}
	found, err := s.ReadJSON(filepath.Join(MessagesDir, identifier+".json"), &message)
	if err != nil {
		return message, err
	}
	if !found {
		return message, mailbox.ErrAbsent
	}
	return message, nil
}

// Put stores a message and indexes it.
func (s *Store) Put(message mailbox.Message) error {
	if !mailbox.ValidMessageID(message.ID) {
		return mailbox.ErrAbsent
	}
	if err := os.MkdirAll(filepath.Join(s.root, MessagesDir), DirMode); err != nil {
		return err
	}
	if err := s.WriteJSON(filepath.Join(MessagesDir, message.ID+".json"), message); err != nil {
		return err
	}
	s.entries[message.ID] = message.Indexed()
	delete(s.broken, message.ID)
	return nil
}

// Remove deletes the file and the index entry of a message.
func (s *Store) Remove(identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	if err := s.RemoveFile(filepath.Join(MessagesDir, identifier+".json")); err != nil {
		return err
	}
	delete(s.entries, identifier)
	delete(s.broken, identifier)
	return nil
}

// Has reports whether a message is indexed.
func (s *Store) Has(identifier string) bool {
	_, known := s.entries[identifier]
	return known
}

// Indexed returns the indexed copy of a message.
func (s *Store) Indexed(identifier string) (mailbox.Message, bool) {
	message, known := s.entries[identifier]
	return message, known
}

// Identifiers lists the indexed message identifiers in order.
func (s *Store) Identifiers() []string {
	return sortedKeys(s.entries)
}

// Unreadable lists the identifiers whose file is corrupt, in order.
func (s *Store) Unreadable() []string {
	return sortedKeys(s.broken)
}

// List returns the indexed messages, newest first.
func (s *Store) List() []mailbox.Message {
	messages := make([]mailbox.Message, 0, len(s.entries))
	for identifier := range s.entries {
		messages = append(messages, s.entries[identifier])
	}
	mailbox.NewestFirst(messages)
	return messages
}

// DropWhere removes the messages that drop selects.
func (s *Store) DropWhere(drop func(mailbox.Message) bool) error {
	messages := s.List()
	for index := range messages {
		if drop(messages[index]) {
			if err := s.Remove(messages[index].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) storedIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, MessagesDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		identifier, isMessage := StripJSON(entry.Name())
		if isMessage && mailbox.ValidMessageID(identifier) {
			names = append(names, identifier)
		}
	}
	return names, nil
}

// StripJSON returns the name without its .json suffix, and whether it had one.
func StripJSON(name string) (string, bool) {
	const suffix = ".json"
	if len(name) <= len(suffix) || name[len(name)-len(suffix):] != suffix {
		return "", false
	}
	return name[:len(name)-len(suffix)], true
}

func sortedKeys[V any](values map[string]V) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for key := range values {
			if !yield(key) {
				return
			}
		}
	})
}

// Count returns the number of indexed messages.
func (s *Store) Count() int {
	return len(s.entries)
}
