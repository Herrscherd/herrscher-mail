package mail

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"
)

func (s *gmailSync) release(ctx context.Context) error {
	due, err := s.dueIdentifiers(time.Now())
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
	doubtful, err := s.doubtfulSnoozes(time.Now())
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
		dates, err := s.library.snoozeDates()
		for _, identifier := range slices.Sorted(maps.Keys(dates)) {
			message, stored := s.library.entries[identifier]
			if stored && dates[identifier].After(now) && hasAnyLabel(message, gmailInbox) {
				doubtful = append(doubtful, identifier)
			}
		}
		return err
	})
	return doubtful, err
}

func (s *gmailSync) waits(identifier string) (bool, error) {
	var waiting bool
	err := s.guard.hold(func() error {
		dates, err := s.library.snoozeDates()
		waiting = hasWaiting(dates, identifier)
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
		entries, err := s.library.dueSnoozes(now)
		for _, entry := range entries {
			due = append(due, entry.ID)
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
	if err != nil || decision != releaseNow {
		return err
	}
	err = s.client.batchModify(ctx, modifyRequest{IDs: []string{identifier}, AddLabelIDs: []string{gmailInbox, gmailUnread}})
	switch {
	case isNotFound(err):
		return s.guard.mutate([]string{identifier}, func() error { return s.library.forgetSnoozes(identifier) })
	case err != nil:
		return err
	}
	return s.guard.mutate([]string{identifier}, func() error { return s.putReleased(identifier) })
}

func (s *gmailSync) decideRelease(identifier string) (releaseDecision, error) {
	var decision releaseDecision
	err := s.guard.hold(func() error {
		var err error
		decision, err = s.library.releaseDecisionFor(identifier, time.Now())
		if err != nil || decision != releaseDrop {
			return err
		}
		return s.library.forgetSnoozes(identifier)
	})
	return decision, err
}

func (s *gmailSync) putReleased(identifier string) error {
	message, err := s.library.get(identifier)
	if errors.Is(err, ErrNoMessage) {
		return s.library.forgetSnoozes(identifier)
	}
	if err != nil {
		return err
	}
	if hasAnyLabel(message, gmailTrash, gmailSpam) {
		return s.library.forgetSnoozes(identifier)
	}
	released := change{add: []string{gmailInbox, gmailUnread}}
	return s.library.put(withLabels(message, released.apply(message.LabelIDs)))
}
