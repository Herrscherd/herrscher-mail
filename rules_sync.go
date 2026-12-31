package mail

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type rulesPass struct {
	library    *library
	exclusions mailbox.Exclusions
	guard      *mailboxGuard
	writer     labelWriter
	settled    func() (map[string]bool, error)
}

func (s *rulesPass) apply(ctx context.Context) error {
	stored, err := s.library.Rules()
	if err != nil || len(stored) == 0 {
		return err
	}
	if _, err = s.library.Horizon(); err != nil {
		return err
	}
	labels, err := s.library.Labels()
	if err != nil {
		return err
	}
	observed := s.guard.now()
	verdicts, planErr := s.planRules(stored, labels)
	if len(verdicts) == 0 {
		return planErr
	}
	return errors.Join(planErr, s.guard.writeRemote(ctx, func() error { return s.commitRules(ctx, verdicts, observed) }))
}

func (s *rulesPass) planRules(stored []mailbox.Rule, labels []mailbox.Label) ([]mailbox.Verdict, error) {
	var verdicts []mailbox.Verdict
	var failures []error
	var checks []mailbox.RuleCheck
	entries := s.library.List()
	for index := range entries {
		entry := entries[index]
		pending := mailbox.UnseenRules(stored, entry)
		if len(pending) == 0 {
			continue
		}
		message, err := s.library.Get(entry.ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if s.exclusions.ExcludesMessage(message) {
			continue
		}
		checks, err = appendRuleChecks(checks[:0], pending)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		verdicts = append(verdicts, mailbox.EvaluateRules(message, checks, labels))
	}
	return verdicts, errors.Join(failures...)
}

func appendRuleChecks(checks []mailbox.RuleCheck, pending []mailbox.Rule) ([]mailbox.RuleCheck, error) {
	for index := range pending {
		rule := pending[index]
		request, err := parseSearch(connector.OperationCall{Values: rule.Conditions})
		if err != nil {
			return checks, err
		}
		checks = append(checks, mailbox.RuleCheck{Rule: rule, Query: request.query})
	}
	return checks, nil
}

func (s *rulesPass) commitRules(ctx context.Context, verdicts []mailbox.Verdict, observed uint64) error {
	verdicts, err := s.settledOnly(verdicts)
	if err != nil {
		return err
	}
	localErr := s.applyLocal(verdicts)
	return errors.Join(localErr, s.commitLabels(ctx, verdicts, observed))
}

func (s *rulesPass) commitLabels(ctx context.Context, verdicts []mailbox.Verdict, observed uint64) error {
	var markOnly, active []mailbox.Verdict
	for index := range verdicts {
		verdict := verdicts[index]
		if s.guard.changedSince(verdict.Message.ID, observed) || verdict.Edit.Empty() {
			markOnly = append(markOnly, verdict)
			continue
		}
		active = append(active, verdict)
	}
	_, staleErr := s.markRules(markOnly)
	failures := []error{staleErr}
	for _, batch := range mailbox.GroupByEdit(active) {
		for start := 0; start < len(batch.Verdicts); start += maxBatchIDs {
			chunk := batch.Verdicts[start:min(start+maxBatchIDs, len(batch.Verdicts))]
			marked, markErr := s.markRules(chunk)
			err := s.sendRules(ctx, marked, batch.Edit)
			failures = append(failures, markErr, err)
			if err != nil && stopsRules(ctx, err) {
				return errors.Join(failures...)
			}
		}
	}
	return errors.Join(failures...)
}

func (s *rulesPass) settledOnly(verdicts []mailbox.Verdict) ([]mailbox.Verdict, error) {
	if s.settled == nil {
		return verdicts, nil
	}
	settled, err := s.settled()
	return slices.DeleteFunc(verdicts, func(verdict mailbox.Verdict) bool { return !settled[verdict.Message.ID] }), err
}

func (s *rulesPass) sendRules(ctx context.Context, verdicts []mailbox.Verdict, edit mailbox.Change) error {
	if len(verdicts) == 0 {
		return nil
	}
	if err := s.writer.relabel(ctx, mailbox.VerdictIDs(verdicts), edit); err != nil {
		if definitelyNotApplied(err) {
			return errors.Join(err, s.unmarkRules(verdicts))
		}
		return errors.Join(err, s.guard.raise(s.library, uncertainRulesNotice(verdicts)))
	}
	return s.relabelRules(verdicts, edit)
}

func stopsRules(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, gmail.ErrBudgetSpent) || errors.Is(err, ErrSignInExpired) || errors.Is(err, connector.ErrForbidden) || isServerError(err) || isIMAPOutage(err) {
		return true
	}
	status, found := errors.AsType[*apiError](err)
	return found && (status.code == http.StatusTooManyRequests || status.code == http.StatusForbidden)
}

func (s *rulesPass) markRules(verdicts []mailbox.Verdict) ([]mailbox.Verdict, error) {
	if len(verdicts) == 0 {
		return nil, nil
	}
	var marked []mailbox.Verdict
	err := s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.Get(verdict.Message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if putErr := s.library.Put(mailbox.MarkVerdict(message, verdict)); putErr != nil {
				failures = append(failures, putErr)
				continue
			}
			marked = append(marked, verdict)
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
	return marked, err
}

func (s *rulesPass) unmarkRules(verdicts []mailbox.Verdict) error {
	return s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.Get(verdict.Message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if putErr := s.library.Put(mailbox.UnmarkVerdict(message, verdict)); putErr != nil {
				failures = append(failures, putErr)
			}
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
}

func (s *rulesPass) relabelRules(verdicts []mailbox.Verdict, edit mailbox.Change) error {
	return s.guard.mutate(mailbox.VerdictIDs(verdicts), func() error { return s.writeLabels(verdicts, edit) })
}

func (s *rulesPass) writeLabels(verdicts []mailbox.Verdict, edit mailbox.Change) error {
	var failures []error
	var touched []string
	for index := range verdicts {
		message, err := s.library.Get(verdicts[index].Message.ID)
		if errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		message = mailbox.WithLabels(message, edit.Apply(message.LabelIDs))
		if putErr := s.library.Put(message); putErr != nil {
			failures = append(failures, putErr)
			continue
		}
		touched = append(touched, message.ID)
	}
	return errors.Join(errors.Join(failures...), settleDates(s.library, touched, edit), s.library.dropIndex())
}

func (l *library) forgetRule(name string) error {
	var failures []error
	entries := l.List()
	for index := range entries {
		entry := entries[index]
		if !slices.Contains(entry.RulesSeen, name) && !slices.Contains(entry.RulesMatched, name) && !slices.Contains(entry.RulesLocal, name) {
			continue
		}
		message, err := l.Get(entry.ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if putErr := l.Put(mailbox.ForgetRule(message, name)); putErr != nil {
			failures = append(failures, putErr)
		}
	}
	return errors.Join(errors.Join(failures...), l.dropIndex())
}

func carryRules(message mailbox.Message, lib *library) (mailbox.Message, error) {
	previous, err := lib.Get(message.ID)
	if _, unreadable := errors.AsType[*unreadableStoredMessageError](err); unreadable {
		message.RulesClosed = true
		return message, nil
	}
	if errors.Is(err, ErrNoMessage) {
		message.RulesClosed = behindHorizon(message, lib)
		return message, nil
	}
	if err != nil {
		return mailbox.Message{}, err
	}
	message.RulesSeen = previous.RulesSeen
	message.RulesMatched = previous.RulesMatched
	message.RulesLocal = previous.RulesLocal
	message.RulesStarted = previous.RulesStarted
	message.RulesClosed = previous.RulesClosed
	return message, nil
}

func behindHorizon(message mailbox.Message, lib *library) bool {
	horizon, err := lib.Horizon()
	if err != nil {
		return true
	}
	return !horizon.IsZero() && !message.Date.After(horizon)
}
