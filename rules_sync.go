package mail

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const horizonFile = "rules_horizon.json"

func (s *gmailSync) applyRules(ctx context.Context) error {
	stored, err := s.library.rules()
	if err != nil || len(stored) == 0 {
		return err
	}
	if _, err = s.library.horizon(); err != nil {
		return err
	}
	labels, err := s.library.labels()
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

func (s *gmailSync) planRules(stored []mailbox.Rule, labels []mailbox.Label) ([]mailbox.Verdict, error) {
	var verdicts []mailbox.Verdict
	var failures []error
	var checks []mailbox.RuleCheck
	entries := s.library.list()
	for index := range entries {
		entry := entries[index]
		pending := mailbox.UnseenRules(stored, entry, rulesFolders())
		if len(pending) == 0 {
			continue
		}
		message, err := s.library.get(entry.ID)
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
		verdicts = append(verdicts, mailbox.EvaluateRules(message, checks, labels, rulesFolders()))
	}
	return verdicts, errors.Join(failures...)
}

func appendRuleChecks(checks []mailbox.RuleCheck, pending []mailbox.Rule) ([]mailbox.RuleCheck, error) {
	for index := range pending {
		rule := pending[index]
		request, err := parseSearch(contracts.OperationCall{Values: rule.Conditions})
		if err != nil {
			return checks, err
		}
		checks = append(checks, mailbox.RuleCheck{Rule: rule, Query: request.query})
	}
	return checks, nil
}

func rulesFolders() mailbox.Folders {
	return mailbox.Folders{Inbox: gmailInbox, Trash: gmailTrash, Spam: gmailSpam}
}

func (s *gmailSync) commitRules(ctx context.Context, verdicts []mailbox.Verdict, observed uint64) error {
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

func (s *gmailSync) sendRules(ctx context.Context, verdicts []mailbox.Verdict, edit mailbox.Change) error {
	if len(verdicts) == 0 {
		return nil
	}
	request := modifyRequest{IDs: mailbox.VerdictIDs(verdicts), AddLabelIDs: edit.Add, RemoveLabelIDs: edit.Remove}
	if err := s.client.batchModify(ctx, request); err != nil {
		if definitelyNotApplied(err) {
			return errors.Join(err, s.unmarkRules(verdicts))
		}
		return errors.Join(err, s.guard.raise(s.library, uncertainRulesNotice(verdicts)))
	}
	return s.relabelRules(verdicts, edit)
}

func stopsRules(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, errBudgetSpent) || errors.Is(err, ErrSignInExpired) || errors.Is(err, contracts.ErrConnectorForbidden) || isServerError(err) {
		return true
	}
	status, found := errors.AsType[*apiError](err)
	return found && (status.code == http.StatusTooManyRequests || status.code == http.StatusForbidden)
}

func (s *gmailSync) markRules(verdicts []mailbox.Verdict) ([]mailbox.Verdict, error) {
	if len(verdicts) == 0 {
		return nil, nil
	}
	var marked []mailbox.Verdict
	err := s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.get(verdict.Message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if putErr := s.library.put(mailbox.MarkVerdict(message, verdict)); putErr != nil {
				failures = append(failures, putErr)
				continue
			}
			marked = append(marked, verdict)
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
	return marked, err
}

func (s *gmailSync) unmarkRules(verdicts []mailbox.Verdict) error {
	return s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.get(verdict.Message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if putErr := s.library.put(mailbox.UnmarkVerdict(message, verdict)); putErr != nil {
				failures = append(failures, putErr)
			}
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
}

func (s *gmailSync) relabelRules(verdicts []mailbox.Verdict, edit mailbox.Change) error {
	return s.guard.mutate(mailbox.VerdictIDs(verdicts), func() error { return s.writeLabels(verdicts, edit) })
}

func (s *gmailSync) writeLabels(verdicts []mailbox.Verdict, edit mailbox.Change) error {
	var failures []error
	var touched []string
	for index := range verdicts {
		message, err := s.library.get(verdicts[index].Message.ID)
		if errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		message = mailbox.WithLabels(message, edit.Apply(message.LabelIDs))
		if putErr := s.library.put(message); putErr != nil {
			failures = append(failures, putErr)
			continue
		}
		touched = append(touched, message.ID)
	}
	return errors.Join(errors.Join(failures...), settleDates(s.library, touched, edit), s.library.dropIndex())
}

func (l *library) forgetRule(name string) error {
	var failures []error
	entries := l.list()
	for index := range entries {
		entry := entries[index]
		if !slices.Contains(entry.RulesSeen, name) && !slices.Contains(entry.RulesMatched, name) {
			continue
		}
		message, err := l.get(entry.ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if putErr := l.put(mailbox.ForgetRule(message, name)); putErr != nil {
			failures = append(failures, putErr)
		}
	}
	return errors.Join(errors.Join(failures...), l.dropIndex())
}

func carryRules(message mailbox.Message, lib *library) (mailbox.Message, error) {
	previous, err := lib.get(message.ID)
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
	message.RulesClosed = previous.RulesClosed
	return message, nil
}

func behindHorizon(message mailbox.Message, lib *library) bool {
	horizon, err := lib.horizon()
	if err != nil {
		return true
	}
	return !horizon.IsZero() && !message.Date.After(horizon)
}

func (l *library) horizon() (time.Time, error) {
	var stamp time.Time
	_, err := l.readJSON(horizonFile, &stamp)
	return stamp, err
}

func (l *library) raiseHorizon(date time.Time) error {
	current, err := l.horizon()
	if err != nil {
		return err
	}
	if !date.After(current) {
		return nil
	}
	return l.writeJSON(horizonFile, date)
}
