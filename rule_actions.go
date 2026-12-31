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
		refused = message.RulesStarted
		fresh := freshWork(message, verdict.Local)
		if len(fresh) == 0 && len(refused) == 0 {
			return nil
		}
		rules := rulesOf(fresh)
		message.RulesLocal = mailbox.UnionIDs(message.RulesLocal, rules)
		message.RulesStarted = rules
		if err := s.putLocal(message); err != nil {
			refused = append(refused, rules...)
			return err
		}
		for _, work := range fresh {
			if workErr := applyLocalWork(s.library, verdict.Message, work.Action); workErr != nil {
				refused = append(refused, work.Rule)
			}
		}
		message.RulesStarted = nil
		return s.putLocal(message)
	})
	return slices.Compact(refused), err
}

func (s *rulesPass) putLocal(message mailbox.Message) error {
	return errors.Join(s.library.Put(message), s.library.dropIndex())
}

func freshWork(message mailbox.Message, works []mailbox.LocalWork) []mailbox.LocalWork {
	return slices.DeleteFunc(slices.Clone(works), func(work mailbox.LocalWork) bool {
		return slices.Contains(message.RulesLocal, work.Rule)
	})
}

func rulesOf(works []mailbox.LocalWork) []string {
	rules := make([]string, 0, len(works))
	for _, work := range works {
		rules = append(rules, work.Rule)
	}
	return rules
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
