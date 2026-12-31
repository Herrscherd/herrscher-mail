package mail

import (
	"errors"
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (s *rulesPass) applyLocal(verdicts []mailbox.Verdict) error {
	var failures []error
	for index := range verdicts {
		refused, err := s.applyVerdictLocal(verdicts[index])
		failures = append(failures, err)
		for _, rule := range refused {
			failures = append(failures, s.guard.raise(s.library, ruleActionNoticeFor(rule)))
		}
	}
	return errors.Join(failures...)
}

func (s *rulesPass) applyVerdictLocal(verdict mailbox.Verdict) ([]string, error) {
	var refused []string
	err := s.guard.hold(func() error {
		added := time.Now().UTC()
		for _, work := range verdict.Local {
			if workErr := applyLocalWork(s.library, verdict.Message, work.Action, added); workErr != nil && !slices.Contains(refused, work.Rule) {
				refused = append(refused, work.Rule)
			}
		}
		return nil
	})
	return refused, err
}

func applyLocalWork(lib *library, message mailbox.Message, action mailbox.LocalAction, added time.Time) error {
	if !action.Valid() {
		return ErrBadRuleAction
	}
	switch action.Kind {
	case mailbox.LocalProject:
		target, err := normalizeTarget(linkProject, action.Name)
		if err != nil {
			return err
		}
		_, err = writeLink(lib, message, linkProject, target)
		return err
	case mailbox.LocalGroup:
		return addMember(lib, action.Name, message, added)
	case mailbox.LocalPDF:
		return queueDeposits(lib, message, added)
	}
	return ErrBadRuleAction
}
