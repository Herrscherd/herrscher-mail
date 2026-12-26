package mail

import (
	"context"
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (s *gmailSync) release(ctx context.Context) error {
	due, err := s.dueIdentifiers(s.clock())
	if err != nil {
		return err
	}
	var failures []error
	for _, identifier := range due {
		failures = append(failures, s.releaseOne(ctx, identifier))
	}
	return errors.Join(failures...)
}

func (s *gmailSync) confirmSnoozes(ctx context.Context) error {
	doubtful, err := s.doubtfulSnoozes(s.clock())
	if err != nil {
		return err
	}
	var failures []error
	for _, identifier := range doubtful {
		failures = append(failures, s.verifyOne(ctx, identifier))
	}
	return errors.Join(failures...)
}

func (s *gmailSync) doubtfulSnoozes(now time.Time) ([]string, error) {
	var doubtful []string
	err := s.guard.hold(func() error {
		snoozes, err := s.library.Snoozes()
		doubtful = snoozes.Doubtful(now, s.library.Indexed)
		return err
	})
	return doubtful, err
}

func (s *gmailSync) waits(identifier string) (bool, error) {
	var waiting bool
	err := s.guard.hold(func() error {
		snoozes, err := s.library.Snoozes()
		waiting = snoozes.Holds(identifier)
		return err
	})
	if errors.Is(err, ErrSnoozesUnreadable) {
		return false, nil
	}
	return waiting, err
}

func (s *gmailSync) dueIdentifiers(now time.Time) ([]string, error) {
	var due []string
	err := s.guard.hold(func() error {
		snoozes, err := s.library.dueSnoozes(now)
		for _, snooze := range snoozes {
			due = append(due, snooze.ID)
		}
		return err
	})
	return due, err
}

func (s *gmailSync) releaseOne(ctx context.Context, identifier string) error {
	return s.guard.writeRemote(ctx, func() error { return s.releaseDue(ctx, identifier) })
}

func (s *gmailSync) releaseDue(ctx context.Context, identifier string) error {
	decision, err := s.decideRelease(identifier)
	if err != nil || decision != mailbox.SnoozeRelease {
		return err
	}
	err = s.client.BatchModify(ctx, gmail.ModifyRequest{IDs: []string{identifier}, AddLabelIDs: []string{mailbox.InboxLabel, mailbox.UnreadLabel}})
	switch {
	case isNotFound(err):
		return s.guard.mutate([]string{identifier}, func() error { return s.library.forgetSnoozes(identifier) })
	case err != nil:
		return err
	}
	return s.guard.mutate([]string{identifier}, func() error { return s.putReleased(identifier) })
}

func (s *gmailSync) decideRelease(identifier string) (mailbox.SnoozeAction, error) {
	var decision mailbox.SnoozeAction
	err := s.guard.hold(func() error {
		var err error
		decision, err = s.library.releaseDecisionFor(identifier, s.clock())
		if err != nil || decision != mailbox.SnoozeDrop {
			return err
		}
		return s.library.forgetSnoozes(identifier)
	})
	return decision, err
}

func (s *gmailSync) putReleased(identifier string) error {
	message, err := s.library.Get(identifier)
	if errors.Is(err, ErrNoMessage) {
		return s.library.forgetSnoozes(identifier)
	}
	if err != nil {
		return err
	}
	if message.InTrashOrSpam() {
		return s.library.forgetSnoozes(identifier)
	}
	released := mailbox.Change{Add: []string{mailbox.InboxLabel, mailbox.UnreadLabel}}
	return s.library.Put(mailbox.WithLabels(message, released.Apply(message.LabelIDs)))
}
