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

type ruleVerdict struct {
	message mailbox.Message
	seen    []string
	matched []string
	edit    change
}

type ruleBatch struct {
	edit     change
	verdicts []ruleVerdict
}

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

func (s *gmailSync) planRules(stored []storedRule, labels []mailbox.Label) ([]ruleVerdict, error) {
	var verdicts []ruleVerdict
	var failures []error
	entries := s.library.list()
	for index := range entries {
		entry := entries[index]
		pending := unseenRules(stored, entry)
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
		verdict, err := evaluateRules(message, pending, labels)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, errors.Join(failures...)
}

func unseenRules(stored []storedRule, entry mailbox.Message) []storedRule {
	if entry.RulesClosed || !arrived(entry) {
		return nil
	}
	var pending []storedRule
	for _, rule := range stored {
		if !entry.Date.Before(rule.Created) && !slices.Contains(entry.RulesSeen, rule.Name) {
			pending = append(pending, rule)
		}
	}
	return pending
}

func arrived(entry mailbox.Message) bool {
	for _, labelID := range entry.LabelIDs {
		switch labelID {
		case mailbox.DraftLabel, gmailSpam, gmailTrash:
			return false
		}
	}
	return !slices.Contains(entry.LabelIDs, mailbox.SentLabel) || slices.Contains(entry.LabelIDs, gmailInbox)
}

func evaluateRules(message mailbox.Message, pending []storedRule, labels []mailbox.Label) (ruleVerdict, error) {
	verdict := ruleVerdict{message: message}
	var claimed []string
	claimedDestination := ""
	for _, rule := range pending {
		request, err := parseSearch(contracts.OperationCall{Values: rule.Conditions})
		if err != nil {
			return ruleVerdict{}, err
		}
		verdict.seen = append(verdict.seen, rule.Name)
		if !request.query.Matches(message) {
			continue
		}
		verdict.matched = append(verdict.matched, rule.Name)
		destination := rule.destination()
		moves := destination == "" || claimedDestination == "" || claimedDestination == destination
		if moves && destination != "" {
			claimedDestination = destination
		}
		full := rule.edit(labels, moves)
		verdict.edit = verdict.edit.with(full.excluding(claimed))
		claimed = unionIDs(claimed, full.ids())
	}
	return verdict, nil
}

func (s *gmailSync) commitRules(ctx context.Context, verdicts []ruleVerdict, observed uint64) error {
	var markOnly, active []ruleVerdict
	for index := range verdicts {
		verdict := verdicts[index]
		if s.guard.changedSince(verdict.message.ID, observed) || verdict.edit.empty() {
			markOnly = append(markOnly, verdict)
			continue
		}
		active = append(active, verdict)
	}
	_, staleErr := s.markRules(markOnly)
	failures := []error{staleErr}
	for _, batch := range groupRules(active) {
		for start := 0; start < len(batch.verdicts); start += maxBatchIDs {
			chunk := batch.verdicts[start:min(start+maxBatchIDs, len(batch.verdicts))]
			marked, markErr := s.markRules(chunk)
			err := s.sendRules(ctx, marked, batch.edit)
			failures = append(failures, markErr, err)
			if err != nil && stopsRules(ctx, err) {
				return errors.Join(failures...)
			}
		}
	}
	return errors.Join(failures...)
}

func (s *gmailSync) sendRules(ctx context.Context, verdicts []ruleVerdict, edit change) error {
	if len(verdicts) == 0 {
		return nil
	}
	request := modifyRequest{IDs: verdictIDs(verdicts), AddLabelIDs: edit.add, RemoveLabelIDs: edit.remove}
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

func groupRules(verdicts []ruleVerdict) []ruleBatch {
	var batches []ruleBatch
	for index := range verdicts {
		verdict := verdicts[index]
		index := slices.IndexFunc(batches, func(batch ruleBatch) bool { return sameEdit(batch.edit, verdict.edit) })
		if index < 0 {
			batches = append(batches, ruleBatch{edit: verdict.edit})
			index = len(batches) - 1
		}
		batches[index].verdicts = append(batches[index].verdicts, verdict)
	}
	return batches
}

func sameEdit(first, second change) bool {
	return slices.Equal(first.add, second.add) && slices.Equal(first.remove, second.remove) && first.clearSnooze == second.clearSnooze
}

func verdictIDs(verdicts []ruleVerdict) []string {
	ids := make([]string, 0, len(verdicts))
	for index := range verdicts {
		verdict := verdicts[index]
		ids = append(ids, verdict.message.ID)
	}
	return ids
}

func (s *gmailSync) markRules(verdicts []ruleVerdict) ([]ruleVerdict, error) {
	if len(verdicts) == 0 {
		return nil, nil
	}
	var marked []ruleVerdict
	err := s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.get(verdict.message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			message.RulesSeen = unionIDs(message.RulesSeen, verdict.seen)
			message.RulesMatched = unionIDs(message.RulesMatched, verdict.matched)
			if putErr := s.library.put(message); putErr != nil {
				failures = append(failures, putErr)
				continue
			}
			marked = append(marked, verdict)
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
	return marked, err
}

func (s *gmailSync) unmarkRules(verdicts []ruleVerdict) error {
	return s.guard.hold(func() error {
		var failures []error
		for index := range verdicts {
			verdict := verdicts[index]
			message, err := s.library.get(verdict.message.ID)
			if errors.Is(err, ErrNoMessage) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if putErr := s.library.put(unmarkVerdict(message, verdict)); putErr != nil {
				failures = append(failures, putErr)
			}
		}
		return errors.Join(errors.Join(failures...), s.library.dropIndex())
	})
}

func unmarkVerdict(message mailbox.Message, verdict ruleVerdict) mailbox.Message {
	for _, name := range verdict.seen {
		message.RulesSeen = withoutName(message.RulesSeen, name)
	}
	for _, name := range verdict.matched {
		message.RulesMatched = withoutName(message.RulesMatched, name)
	}
	return message
}

func (s *gmailSync) relabelRules(verdicts []ruleVerdict, edit change) error {
	return s.guard.mutate(verdictIDs(verdicts), func() error { return s.writeLabels(verdicts, edit) })
}

func (s *gmailSync) writeLabels(verdicts []ruleVerdict, edit change) error {
	var failures []error
	var touched []string
	for index := range verdicts {
		message, err := s.library.get(verdicts[index].message.ID)
		if errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		message = mailbox.WithLabels(message, edit.apply(message.LabelIDs))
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
		message.RulesSeen = withoutName(message.RulesSeen, name)
		message.RulesMatched = withoutName(message.RulesMatched, name)
		if putErr := l.put(message); putErr != nil {
			failures = append(failures, putErr)
		}
	}
	return errors.Join(errors.Join(failures...), l.dropIndex())
}

func withoutName(names []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(other string) bool { return other == name })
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
