package mail

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	storeDirMode      = 0o700
	messagesDir       = "messages"
	labelsFile        = "labels.json"
	indexFile         = "index.json"
	syncFile          = "sync.json"
	maxStoredMessages = 5000
)

var errCorrupt = errors.New("a stored file is not readable JSON")

type library struct {
	root          string
	entries       map[string]mailbox.Message
	broken        map[string]bool
	removeTree    func(string) error
	syncDirectory func(string) error
	files         fileOps
}

type fileOps struct {
	rename func(oldpath, newpath string) error
	remove func(path string) error
}

func osFiles() fileOps {
	return fileOps{rename: os.Rename, remove: os.Remove}
}

func newLibrary(root string, files fileOps) *library {
	return &library{root: root, entries: make(map[string]mailbox.Message), broken: make(map[string]bool), removeTree: os.RemoveAll, syncDirectory: syncDir, files: files}
}

func openLibrary(root string) (*library, error) {
	return openLibraryWith(root, osFiles())
}

func openLibraryWith(root string, files fileOps) (*library, error) {
	lib := newLibrary(root, files)
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return lib, nil
	} else if err != nil {
		return nil, err
	}
	names, err := lib.storedIDs()
	if err != nil {
		return nil, err
	}
	var indexed []indexedEntry
	found, err := lib.readJSON(indexFile, &indexed)
	if err != nil && !errors.Is(err, errCorrupt) {
		return nil, err
	}
	if found && err == nil && lib.indexMatches(indexed, names) {
		lib.fill(indexed)
		return lib, nil
	}
	if err := lib.rebuild(names); err != nil {
		return nil, err
	}
	return lib, nil
}

func (l *library) prepare() error {
	if err := os.MkdirAll(filepath.Join(l.root, messagesDir), storeDirMode); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(l.root, indexFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type indexedEntry struct {
	Message  mailbox.Message `json:"message"`
	Size     int64           `json:"size"`
	Modified int64           `json:"modified"`
}

func (l *library) indexMatches(indexed []indexedEntry, names []string) bool {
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
		stamp, err := l.stamp(entry.Message.ID)
		if err != nil || stamp.size != entry.Size || stamp.modified != entry.Modified {
			return false
		}
	}
	return true
}

type fileStamp struct {
	size     int64
	modified int64
}

func (l *library) stamp(identifier string) (fileStamp, error) {
	info, err := os.Stat(filepath.Join(l.root, messagesDir, identifier+".json"))
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{size: info.Size(), modified: info.ModTime().UnixNano()}, nil
}

func (l *library) fill(indexed []indexedEntry) {
	for index := range indexed {
		entry := &indexed[index]
		l.entries[entry.Message.ID] = entry.Message
	}
}

func (l *library) rebuild(names []string) error {
	for _, identifier := range names {
		message, err := l.load(identifier)
		switch {
		case errors.Is(err, mailbox.ErrAbsent):
			continue
		case errors.Is(err, errCorrupt):
			l.broken[identifier] = true
		case err != nil:
			return err
		default:
			l.entries[identifier] = message.Indexed()
		}
	}
	return nil
}

func (l *library) storedIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(l.root, messagesDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		identifier, isMessage := stripJSON(entry.Name())
		if isMessage && mailbox.ValidMessageID(identifier) {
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

func (l *library) identifiers() []string {
	return slices.Sorted(func(yield func(string) bool) {
		for identifier := range l.entries {
			if !yield(identifier) {
				return
			}
		}
	})
}

func (l *library) brokenIDs() []string {
	return slices.Sorted(func(yield func(string) bool) {
		for identifier := range l.broken {
			if !yield(identifier) {
				return
			}
		}
	})
}

func (l *library) get(identifier string) (mailbox.Message, error) {
	message, err := l.load(identifier)
	if errors.Is(err, errCorrupt) {
		return mailbox.Message{}, &mailbox.UnreadableError{ID: identifier}
	}
	return message, err
}

func (l *library) load(identifier string) (mailbox.Message, error) {
	var message mailbox.Message
	if !mailbox.ValidMessageID(identifier) {
		return message, mailbox.ErrAbsent
	}
	found, err := l.readJSON(filepath.Join(messagesDir, identifier+".json"), &message)
	if err != nil {
		return message, err
	}
	if !found {
		return message, mailbox.ErrAbsent
	}
	return message, nil
}

func (l *library) put(message mailbox.Message) error {
	if !mailbox.ValidMessageID(message.ID) {
		return mailbox.ErrAbsent
	}
	if err := os.MkdirAll(filepath.Join(l.root, messagesDir), storeDirMode); err != nil {
		return err
	}
	if err := l.writeJSON(filepath.Join(messagesDir, message.ID+".json"), message); err != nil {
		return err
	}
	l.entries[message.ID] = message.Indexed()
	delete(l.broken, message.ID)
	if slices.Contains(message.LabelIDs, gmailInbox) {
		return l.forgetWaiting(message.ID)
	}
	return nil
}

func (l *library) remove(identifier string) error {
	if err := l.discard(identifier); err != nil {
		return err
	}
	return l.forgetWaiting(identifier)
}

func (l *library) discard(identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	if err := l.removeFile(filepath.Join(messagesDir, identifier+".json")); err != nil {
		return err
	}
	delete(l.entries, identifier)
	delete(l.broken, identifier)
	return nil
}

func (l *library) fileExists(name string) (bool, error) {
	_, err := os.Stat(filepath.Join(l.root, name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (l *library) removeFile(name string) error {
	err := l.files.remove(filepath.Join(l.root, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *library) list() []mailbox.Message {
	messages := make([]mailbox.Message, 0, len(l.entries))
	for identifier := range l.entries {
		messages = append(messages, l.entries[identifier])
	}
	mailbox.NewestFirst(messages)
	return messages
}

func (l *library) dropWhere(drop func(mailbox.Message) bool) error {
	messages := l.list()
	for index := range messages {
		if drop(messages[index]) {
			if err := l.discard(messages[index].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *library) evict(limit int, waiting map[string]time.Time) error {
	if len(l.entries) <= limit {
		return nil
	}
	victims := l.victims(limit, waiting)
	if err := l.raiseHorizon(latestDate(victims)); err != nil {
		return err
	}
	var failures []error
	for index := range victims {
		failures = append(failures, l.remove(victims[index].ID))
	}
	return errors.Join(failures...)
}

func (l *library) victims(limit int, waiting map[string]time.Time) []mailbox.Message {
	oldest := l.list()
	slices.Reverse(oldest)
	var victims []mailbox.Message
	for index := range oldest {
		if len(l.entries)-len(victims) <= limit {
			break
		}
		if oldest[index].Starred || hasWaiting(waiting, oldest[index].ID) {
			continue
		}
		victims = append(victims, oldest[index])
	}
	return victims
}

func latestDate(messages []mailbox.Message) time.Time {
	var latest time.Time
	for index := range messages {
		if messages[index].Date.After(latest) {
			latest = messages[index].Date
		}
	}
	return latest
}

func hasWaiting(waiting map[string]time.Time, identifier string) bool {
	_, found := waiting[identifier]
	return found
}

func (l *library) flush() error {
	messages := l.list()
	indexed := make([]indexedEntry, 0, len(messages))
	for index := range messages {
		stamp, err := l.stamp(messages[index].ID)
		if err != nil {
			return err
		}
		indexed = append(indexed, indexedEntry{Message: messages[index], Size: stamp.size, Modified: stamp.modified})
	}
	return l.writeJSON(indexFile, indexed)
}

func (l *library) labels() ([]mailbox.Label, error) {
	var labels []mailbox.Label
	_, err := l.readJSON(labelsFile, &labels)
	if errors.Is(err, errCorrupt) {
		return nil, nil
	}
	if err != nil {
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
	if err := temporary.Sync(); err != nil {
		return errors.Join(err, closeAndRemove(temporary))
	}
	if err := temporary.Close(); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	if err := l.files.rename(temporary.Name(), target); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return l.syncDirectory(filepath.Dir(target))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	handle, err := root.Open(".")
	if err != nil {
		return errors.Join(err, root.Close())
	}
	return errors.Join(handle.Sync(), handle.Close(), root.Close())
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
		return true, errCorrupt
	}
	return true, nil
}
