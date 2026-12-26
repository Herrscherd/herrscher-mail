package mail

import (
	"errors"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	syncFile          = "sync.json"
	maxStoredMessages = 5000
)

type library struct {
	*disk.Store
}

func newLibrary(root string, files disk.Files) *library {
	return &library{disk.New(root, files)}
}

func openLibrary(root string) (*library, error) {
	return openLibraryWith(root, disk.OSFiles())
}

func openLibraryWith(root string, files disk.Files) (*library, error) {
	store, err := disk.Open(root, files)
	if err != nil {
		return nil, err
	}
	return &library{store}, nil
}

func (l *library) Get(identifier string) (mailbox.Message, error) {
	message, err := l.Store.Get(identifier)
	return message, storeRefusal(err)
}

func (l *library) Load(identifier string) (mailbox.Message, error) {
	message, err := l.Store.Load(identifier)
	return message, storeRefusal(err)
}

func (l *library) Put(message mailbox.Message) error {
	if err := l.Store.Put(message); err != nil {
		return storeRefusal(err)
	}
	if slices.Contains(message.LabelIDs, gmailInbox) {
		return l.forgetWaiting(message.ID)
	}
	return nil
}

func (l *library) Remove(identifier string) error {
	if err := l.discard(identifier); err != nil {
		return err
	}
	return l.forgetWaiting(identifier)
}

func (l *library) discard(identifier string) error {
	return l.Store.Remove(identifier)
}

func storeRefusal(err error) error {
	if errors.Is(err, mailbox.ErrAbsent) {
		return ErrNoMessage
	}
	if unreadable, ok := errors.AsType[*mailbox.UnreadableError](err); ok {
		return &unreadableStoredMessageError{id: unreadable.ID}
	}
	return err
}

func (l *library) evict(limit int, waiting map[string]time.Time) error {
	if l.Count() <= limit {
		return nil
	}
	victims := l.victims(limit, waiting)
	if err := l.RaiseHorizon(latestDate(victims)); err != nil {
		return err
	}
	var failures []error
	for index := range victims {
		failures = append(failures, l.Remove(victims[index].ID))
	}
	return errors.Join(failures...)
}

func (l *library) victims(limit int, waiting map[string]time.Time) []mailbox.Message {
	oldest := l.List()
	slices.Reverse(oldest)
	var victims []mailbox.Message
	for index := range oldest {
		if l.Count()-len(victims) <= limit {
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
