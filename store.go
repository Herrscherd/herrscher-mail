package mail

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

const (
	storeDirMode      = 0o700
	messagesDir       = "messages"
	labelsFile        = "labels.json"
	indexFile         = "index.json"
	syncFile          = "sync.json"
	maxStoredMessages = 5000
)

type library struct {
	root    string
	entries map[string]Message
}

func openLibrary(root string) (*library, error) {
	lib := &library{root: root, entries: make(map[string]Message)}
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return lib, nil
	} else if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, messagesDir), storeDirMode); err != nil {
		return nil, err
	}
	names, err := lib.storedIDs()
	if err != nil {
		return nil, err
	}
	var indexed []Message
	found, err := lib.readJSON(indexFile, &indexed)
	if err != nil && !errors.Is(err, errCorrupt) {
		return nil, err
	}
	if found && err == nil && sameEntries(indexed, names) {
		lib.fill(indexed)
		return lib, nil
	}
	if err := lib.rebuild(names); err != nil {
		return nil, err
	}
	if err := lib.flush(); err != nil {
		return nil, err
	}
	return lib, nil
}

var errCorrupt = errors.New("a stored file is not readable JSON")

func sameEntries(indexed []Message, names []string) bool {
	if len(indexed) != len(names) {
		return false
	}
	stored := make(map[string]bool, len(names))
	for _, identifier := range names {
		stored[identifier] = true
	}
	for index := range indexed {
		if !stored[indexed[index].ID] {
			return false
		}
	}
	return true
}

func (l *library) fill(indexed []Message) {
	for index := range indexed {
		l.entries[indexed[index].ID] = indexed[index]
	}
}

func (l *library) rebuild(names []string) error {
	l.entries = make(map[string]Message, len(names))
	for _, identifier := range names {
		message, err := l.get(identifier)
		if err != nil {
			return err
		}
		l.entries[identifier] = message.indexed()
	}
	return nil
}

func (l *library) storedIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(l.root, messagesDir))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		identifier, isMessage := stripJSON(entry.Name())
		if isMessage && validMessageID(identifier) {
			names = append(names, identifier)
		}
	}
	return names, nil
}

func stripJSON(name string) (string, bool) {
	const suffix = ".json"
	if len(name) <= len(suffix) || name[len(name)-len(suffix):] != suffix {
		return "", false
	}
	return name[:len(name)-len(suffix)], true
}

func (l *library) has(identifier string) bool {
	_, known := l.entries[identifier]
	return known
}

func (l *library) get(identifier string) (Message, error) {
	var message Message
	if !validMessageID(identifier) {
		return message, ErrNoMessage
	}
	found, err := l.readJSON(filepath.Join(messagesDir, identifier+".json"), &message)
	if err != nil {
		return message, err
	}
	if !found {
		return message, ErrNoMessage
	}
	return message, nil
}

func (l *library) put(message Message) error {
	if !validMessageID(message.ID) {
		return ErrNoMessage
	}
	if err := l.writeJSON(filepath.Join(messagesDir, message.ID+".json"), message); err != nil {
		return err
	}
	l.entries[message.ID] = message.indexed()
	return nil
}

func (l *library) remove(identifier string) error {
	if !validMessageID(identifier) {
		return nil
	}
	err := os.Remove(filepath.Join(l.root, messagesDir, identifier+".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(l.entries, identifier)
	return nil
}

func (l *library) list() []Message {
	messages := make([]Message, 0, len(l.entries))
	for identifier := range l.entries {
		messages = append(messages, l.entries[identifier])
	}
	newestFirst(messages)
	return messages
}

func (l *library) dropWhere(drop func(Message) bool) error {
	messages := l.list()
	for index := range messages {
		if drop(messages[index]) {
			if err := l.remove(messages[index].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *library) evict(limit int) error {
	if len(l.entries) <= limit {
		return nil
	}
	oldest := l.list()
	slices.Reverse(oldest)
	for index := range oldest {
		if len(l.entries) <= limit {
			return nil
		}
		if oldest[index].Starred {
			continue
		}
		if err := l.remove(oldest[index].ID); err != nil {
			return err
		}
	}
	return nil
}

func (l *library) flush() error {
	return l.writeJSON(indexFile, l.list())
}

func (l *library) labels() ([]Label, error) {
	var labels []Label
	if _, err := l.readJSON(labelsFile, &labels); err != nil {
		return nil, err
	}
	return labels, nil
}

func (l *library) writeJSON(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	target := filepath.Join(l.root, name)
	temporary, err := os.CreateTemp(filepath.Dir(target), ".write-*")
	if err != nil {
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		return errors.Join(err, closeAndRemove(temporary))
	}
	if err := temporary.Close(); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	if err := os.Rename(temporary.Name(), target); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return nil
}

func closeAndRemove(file *os.File) error {
	closeErr := file.Close()
	return errors.Join(closeErr, os.Remove(file.Name()))
}

func (l *library) readJSON(name string, into any) (bool, error) {
	root, err := os.OpenRoot(l.root)
	if err != nil {
		return false, err
	}
	raw, readErr := root.ReadFile(name)
	closeErr := root.Close()
	if errors.Is(readErr, os.ErrNotExist) {
		return false, nil
	}
	if err := errors.Join(readErr, closeErr); err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return true, errors.Join(errCorrupt, err)
	}
	return true, nil
}
