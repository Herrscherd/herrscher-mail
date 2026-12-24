package mail

import (
	"context"
	"errors"
	"slices"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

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
	verdicts, err := s.planRules(stored, labels)
	if err != nil || len(verdicts) == 0 {
		return err
	}
	return s.guard.writeRemote(ctx, func() error { return s.commitRules(ctx, verdicts, observed) })
}

func (s *gmailSync) planRules(stored []storedRule, labels []Label) ([]ruleVerdict, error) {
	var verdicts []ruleVerdict
	entries := s.library.list()
	for index := range entries {
		entry := entries[index]
		pending := unseenRules(stored, entry)
		if len(pending) == 0 {
			continue
		}
		message, err := s.library.get(entry.ID)
		if err != nil {
			return nil, err
		}
		if s.exclusions.excludesMessage(message) {
			continue
		}
		verdict, err := evaluateRules(message, pending, labels)
		if err != nil {
			return nil, err
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, nil
}

func unseenRules(stored []storedRule, entry Message) []storedRule {
	var pending []storedRule
	for _, rule := range stored {
		if !entry.Date.Before(rule.Created) && !slices.Contains(entry.RulesSeen, rule.Name) {
			pending = append(pending, rule)
		}
	}
	return pending
}

func evaluateRules(message Message, pending []storedRule, labels []Label) (ruleVerdict, error) {
	verdict := ruleVerdict{message: message}
	var claimed []string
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
		full := rule.edit(labels)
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
	if err := errors.Join(s.settleRules(changed, false, change{}), s.settleRules(idle, true, change{})); err != nil {
		return err
	}
	for _, batch := range groupRules(active) {
		for start := 0; start < len(batch.verdicts); start += maxBatchIDs {
			chunk := batch.verdicts[start:min(start+maxBatchIDs, len(batch.verdicts))]
			request := modifyRequest{IDs: verdictIDs(chunk), AddLabelIDs: batch.edit.add, RemoveLabelIDs: batch.edit.remove}
			if err := s.client.batchModify(ctx, request); err != nil {
				return err
			}
			if err := s.settleRules(chunk, true, batch.edit); err != nil {
				return err
			}
		}
	}
	return nil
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
		if owned {
			message.RulesMatched = unionIDs(message.RulesMatched, verdict.matched)
			message = withLabels(message, edit.apply(message.LabelIDs))
		}
		if err := s.library.put(message); err != nil {
			failures = append(failures, err)
			continue
		}
		touched = append(touched, message.ID)
	}
	return errors.Join(errors.Join(failures...), settleDates(s.library, touched, edit), s.library.dropIndex())
}

func carryRules(message Message, lib *library) Message {
	previous, err := lib.get(message.ID)
	if err != nil {
		return message
	}
	message.RulesSeen = previous.RulesSeen
	message.RulesMatched = previous.RulesMatched
	return message
}
