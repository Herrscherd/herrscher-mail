package mail

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const horizonFile = "rules_horizon.json"

type ruleVerdict struct {
	message Message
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

func (s *gmailSync) planRules(stored []storedRule, labels []Label) ([]ruleVerdict, error) {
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
		if s.exclusions.excludesMessage(message) {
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

func unseenRules(stored []storedRule, entry Message) []storedRule {
	if !arrived(entry) {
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

func arrived(entry Message) bool {
	for _, labelID := range entry.LabelIDs {
		switch labelID {
		case gmailDraft, gmailSpam, gmailTrash:
			return false
		}
	}
	return !slices.Contains(entry.LabelIDs, gmailSent) || slices.Contains(entry.LabelIDs, gmailInbox)
}

func evaluateRules(message Message, pending []storedRule, labels []Label) (ruleVerdict, error) {
	verdict := ruleVerdict{message: message}
	var claimed []string
	claimedDestination := ""
	for _, rule := range pending {
		request, err := parseSearch(contracts.OperationCall{Values: rule.Conditions})
		if err != nil {
			return ruleVerdict{}, err
		}
		verdict.seen = append(verdict.seen, rule.Name)
		if !request.matches(message) {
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
	var changed, idle, active []ruleVerdict
	for index := range verdicts {
		verdict := verdicts[index]
		switch {
		case s.guard.changedSince(verdict.message.ID, observed):
			changed = append(changed, verdict)
		case verdict.edit.empty():
			idle = append(idle, verdict)
		default:
			active = append(active, verdict)
		}
	}
	failures := []error{s.settleRules(changed, false, change{}), s.settleRules(idle, true, change{})}
	for _, batch := range groupRules(active) {
		for start := 0; start < len(batch.verdicts); start += maxBatchIDs {
			chunk := batch.verdicts[start:min(start+maxBatchIDs, len(batch.verdicts))]
			request := modifyRequest{IDs: verdictIDs(chunk), AddLabelIDs: batch.edit.add, RemoveLabelIDs: batch.edit.remove}
			if err := s.client.batchModify(ctx, request); err != nil {
				failures = append(failures, err)
				if stopsRules(ctx, err) {
					return errors.Join(failures...)
				}
				continue
			}
			failures = append(failures, s.settleRules(chunk, true, batch.edit))
		}
	}
	return errors.Join(failures...)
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

func (s *gmailSync) settleRules(verdicts []ruleVerdict, owned bool, edit change) error {
	if len(verdicts) == 0 {
		return nil
	}
	apply := func() error { return s.writeVerdicts(verdicts, owned, edit) }
	if owned && !edit.empty() {
		return s.guard.mutate(verdictIDs(verdicts), apply)
	}
	return s.guard.hold(apply)
}

func (s *gmailSync) writeVerdicts(verdicts []ruleVerdict, owned bool, edit change) error {
	var failures []error
	var touched []string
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
		if owned {
			message = withLabels(message, edit.apply(message.LabelIDs))
		}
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

func carryRules(message Message, lib *library) (Message, error) {
	previous, err := lib.get(message.ID)
	if _, unreadable := errors.AsType[*unreadableStoredMessageError](err); unreadable {
		return settledRules(message, lib)
	}
	if errors.Is(err, ErrNoMessage) {
		return settledBeforeHorizon(message, lib)
	}
	if err != nil {
		return Message{}, err
	}
	message.RulesSeen = previous.RulesSeen
	message.RulesMatched = previous.RulesMatched
	return message, nil
}

func settledBeforeHorizon(message Message, lib *library) (Message, error) {
	horizon, err := lib.horizon()
	if err != nil {
		return Message{}, err
	}
	if horizon.IsZero() || message.Date.After(horizon) {
		return message, nil
	}
	return settledRules(message, lib)
}

func settledRules(message Message, lib *library) (Message, error) {
	stored, err := lib.rules()
	if err != nil {
		return Message{}, err
	}
	names := make([]string, 0, len(stored))
	for index := range stored {
		names = append(names, stored[index].Name)
	}
	message.RulesSeen = names
	return message, nil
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
