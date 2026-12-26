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
	if slices.Contains(message.LabelIDs, mailbox.InboxLabel) {
		return l.forgetWaiting(message.ID)
	}
	return nil
}

func (l *library) Remove(identifier string) error {
	if err := l.Discard(identifier); err != nil {
		return err
	}
	return l.forgetWaiting(identifier)
}

func (l *library) Horizon() (time.Time, error) {
	horizon, err := l.Store.Horizon()
	return horizon, unreadableAs(err, ErrHorizonUnreadable)
}

func (l *library) RaiseHorizon(date time.Time) error {
	return unreadableAs(l.Store.RaiseHorizon(date), ErrHorizonUnreadable)
}

func (l *library) Notices() (mailbox.NoticeState, error) {
	state, err := l.Store.Notices()
	return state, unreadableAs(err, ErrNoticesUnreadable)
}

func unreadableAs(err, refusal error) error {
	if errors.Is(err, disk.ErrCorrupt) {
		return refusal
	}
	return err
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

func (l *library) evict(limit int, protected mailbox.Protected) error {
	if l.Count() <= limit {
		return nil
	}
	eviction := mailbox.Evict(l.List(), limit, protected)
	if err := l.RaiseHorizon(eviction.Horizon); err != nil {
		return err
	}
	var failures []error
	for index := range eviction.Victims {
		failures = append(failures, l.Remove(eviction.Victims[index].ID))
	}
	return errors.Join(failures...)
}
