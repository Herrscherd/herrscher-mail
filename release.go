package mail

import (
	"context"
	"errors"
	"time"
)

func (s *gmailSync) release(ctx context.Context) error {
	due, err := s.library.dueSnoozes(time.Now())
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range due {
		failures = append(failures, s.releaseOne(ctx, entry.ID))
	}
	return errors.Join(failures...)
}

func (s *gmailSync) releaseOne(ctx context.Context, identifier string) error {
	request := modifyRequest{IDs: []string{identifier}, AddLabelIDs: []string{gmailInbox, gmailUnread}}
	err := s.client.batchModify(ctx, request)
	guard := guardOf(s.library.root)
	switch {
	case isNotFound(err):
		return guard.mutate([]string{identifier}, func() error { return s.library.forgetSnooze(identifier) })
	case err != nil:
		return err
	}
	return guard.mutate([]string{identifier}, func() error { return s.putReleased(identifier) })
}

func (s *gmailSync) putReleased(identifier string) error {
	message, err := s.library.get(identifier)
	if errors.Is(err, ErrNoMessage) {
		return s.library.forgetSnooze(identifier)
	}
	if err != nil {
		return err
	}
	released := change{add: []string{gmailInbox, gmailUnread}}
	return s.library.put(withLabels(message, released.apply(message.LabelIDs)))
}
