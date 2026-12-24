package mail

import (
	"context"
	"errors"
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
	observed, decision, err := s.decideRelease(identifier)
	if err != nil || decision != releaseNow {
		return err
	}
	err = s.client.batchModify(ctx, modifyRequest{IDs: []string{identifier}, AddLabelIDs: []string{gmailInbox, gmailUnread}})
	switch {
	case isNotFound(err):
		return s.guard.settle([]string{identifier}, observed, func([]string) error {
			return s.library.forgetSnoozes(identifier)
		})
	case err != nil:
		return err
	}
	return s.guard.settle([]string{identifier}, observed, func([]string) error {
		return s.putReleased(identifier)
	})
}

func (s *gmailSync) decideRelease(identifier string) (uint64, releaseDecision, error) {
	var observed uint64
	var decision releaseDecision
	err := s.guard.hold(func() error {
		observed = s.guard.sequence
		var err error
		decision, err = s.library.releaseDecisionFor(identifier, time.Now(), s.exclusions.excludesMessage)
		return err
	})
	if err != nil || decision != releaseDrop {
		return observed, decision, err
	}
	return observed, releaseWait, s.guard.settle([]string{identifier}, observed, func([]string) error {
		return s.library.forgetSnoozes(identifier)
	})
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
