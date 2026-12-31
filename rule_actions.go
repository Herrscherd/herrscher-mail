package mail

import (
	"errors"
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (s *rulesPass) applyLocal(verdicts []mailbox.Verdict) error {
	var failures []error
	for index := range verdicts {
		if len(verdicts[index].Local) == 0 {
			continue
		}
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
		message, err := s.library.Get(verdict.Message.ID)
		if errors.Is(err, ErrNoMessage) {
			return nil
		}
		if err != nil {
			return err
		}
		var applied []string
		for _, work := range verdict.Local {
			if slices.Contains(message.RulesLocal, work.Rule) {
				continue
			}
			applied = append(applied, work.Rule)
			if workErr := applyLocalWork(s.library, verdict.Message, work.Action); workErr != nil {
				refused = append(refused, work.Rule)
			}
		}
		if len(applied) == 0 {
			return nil
		}
		message.RulesLocal = mailbox.UnionIDs(message.RulesLocal, applied)
		return errors.Join(s.library.Put(message), s.library.dropIndex())
	})
	return slices.Compact(refused), err
}

func applyLocalWork(lib *library, message mailbox.Message, action mailbox.LocalAction) error {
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
		return addMember(lib, action.Name, message)
	case mailbox.LocalPDF:
		return queueDeposits(lib, message)
	}
	return ErrBadRuleAction
}
