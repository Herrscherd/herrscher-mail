package mailbox

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// UserLabelType is the type of the labels that a rule may act on.
	UserLabelType = "user"
	// ActionArchive is the action and the folder of the messages out of the inbox.
	ActionArchive = "archive"
	// ActionTrash is the action and the folder of the messages in the trash.
	ActionTrash = "trash"

	maxRules       = 50
	maxRuleActions = 5
	ruleLabel      = "label"
	ruleUnlabel    = "unlabel"
	ruleSeparator  = ":"
	ruleStar       = "star"
	ruleUnstar     = "unstar"
	ruleRead       = "read"
	ruleUnread     = "unread"
)

var (
	// ErrRuleName refuses a rule name that is not a lowercase word of letters, digits, hyphens or underscores.
	ErrRuleName = errors.New("a rule name is 1 to 64 lowercase letters, digits, hyphens or underscores, starting with a letter or a digit")
	// ErrRuleAction refuses an action that is not one of the actions of a rule, or two moves in one rule.
	ErrRuleAction = errors.New("a rule action is star, unstar, read, unread, archive, trash, label:NAME, unlabel:NAME, project:NAME, group:NAME or file-pdf")
	// ErrRuleNoAction refuses a rule without any action.
	ErrRuleNoAction = errors.New("a rule needs at least one action")
	// ErrRuleTooManyActions refuses a rule with more actions than it may hold.
	ErrRuleTooManyActions = errors.New("a rule holds at most 5 actions")
	// ErrRuleUnknownLabel refuses a rule action on a label the box does not hold.
	ErrRuleUnknownLabel = errors.New("no such label in this mailbox")
	// ErrRuleSystemLabel refuses a rule action on a system label.
	ErrRuleSystemLabel = errors.New("a rule acts on your own labels only, archive and trash are the rule actions for moving a message")
	// ErrRuleFull refuses a new rule once the box holds the most rules it may.
	ErrRuleFull = errors.New("a mailbox holds at most 50 rules")
)

var ruleNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Rule is a stored rule: its name, its creation, its conditions as typed and its actions as typed.
type Rule struct {
	Name       string            `json:"name"`
	Created    time.Time         `json:"created"`
	Conditions map[string]string `json:"conditions"`
	Actions    []string          `json:"actions"`
}

// RuleCheck is a pending rule with its search request already built.
type RuleCheck struct {
	Rule  Rule
	Query Query
}

// Verdict is what the pending rules decided for one message: the rules seen and matched, and the change they make.
type Verdict struct {
	Message Message
	Seen    []string
	Matched []string
	Edit    Change
	Local   []LocalWork
}

// Batch groups the verdicts that make the same change.
type Batch struct {
	Edit     Change
	Verdicts []Verdict
}

// ParseRuleName checks the name of a rule.
func ParseRuleName(raw string) (string, error) {
	if !ruleNamePattern.MatchString(raw) {
		return "", ErrRuleName
	}
	return raw, nil
}

// ParseRuleActions reads the comma-separated actions of a rule and checks them.
func ParseRuleActions(raw string) ([]string, error) {
	var actions []string
	for _, field := range strings.Split(raw, ",") {
		token := strings.TrimSpace(field)
		if token == "" {
			continue
		}
		if !validRuleAction(token) {
			return nil, ErrRuleAction
		}
		actions = append(actions, token)
	}
	switch {
	case len(actions) == 0:
		return nil, ErrRuleNoAction
	case len(actions) > maxRuleActions:
		return nil, ErrRuleTooManyActions
	case destinationCount(actions) > 1:
		return nil, ErrRuleAction
	}
	return actions, nil
}

// CheckRuleAction refuses an action on a label the box does not hold or on a system label.
func CheckRuleAction(token string, labels []Label) error {
	if isFixedAction(token) || isLocalToken(token) {
		return nil
	}
	_, name, _ := strings.Cut(token, ruleSeparator)
	label, found := ruleLabelOf(labels, name)
	switch {
	case !found:
		return ErrRuleUnknownLabel
	case label.Type != UserLabelType:
		return ErrRuleSystemLabel
	}
	return nil
}

// UpsertRule replaces the rule of the same name and keeps its creation, or appends the rule while the box has room.
func UpsertRule(stored []Rule, rule Rule) ([]Rule, error) {
	index := slices.IndexFunc(stored, func(existing Rule) bool { return existing.Name == rule.Name })
	if index >= 0 {
		rule.Created = stored[index].Created
		stored[index] = rule
		return stored, nil
	}
	if len(stored) >= maxRules {
		return nil, ErrRuleFull
	}
	return append(stored, rule), nil
}

// UnseenRules lists the rules that a message has not been checked against, once it has arrived and while it is open.
func UnseenRules(stored []Rule, entry Message) []Rule {
	if entry.RulesClosed || !arrived(entry) {
		return nil
	}
	var pending []Rule
	for _, rule := range stored {
		if !entry.Date.Before(rule.Created) && !slices.Contains(entry.RulesSeen, rule.Name) {
			pending = append(pending, rule)
		}
	}
	return pending
}

// EvaluateRules checks the pending rules of a message in order: the first move claims the destination, and the first rule to name a label claims it.
func EvaluateRules(message Message, checks []RuleCheck, labels []Label) Verdict {
	verdict := Verdict{Message: message}
	var claimed []string
	claimedDestination := ""
	for index := range checks {
		check := checks[index]
		verdict.Seen = append(verdict.Seen, check.Rule.Name)
		if !check.Query.Matches(message) {
			continue
		}
		verdict.Matched = append(verdict.Matched, check.Rule.Name)
		verdict.Local = append(verdict.Local, check.Rule.localWork()...)
		destination := check.Rule.destination()
		moves := destination == "" || claimedDestination == "" || claimedDestination == destination
		if moves && destination != "" {
			claimedDestination = destination
		}
		full := check.Rule.edit(labels, moves)
		verdict.Edit = verdict.Edit.with(full.excluding(claimed))
		claimed = UnionIDs(claimed, full.ids())
	}
	return verdict
}

// GroupByEdit batches the verdicts that make the same change, in the order of their first change.
func GroupByEdit(verdicts []Verdict) []Batch {
	var batches []Batch
	for index := range verdicts {
		verdict := verdicts[index]
		position := slices.IndexFunc(batches, func(batch Batch) bool { return batch.Edit.sameEdit(verdict.Edit) })
		if position < 0 {
			batches = append(batches, Batch{Edit: verdict.Edit})
			position = len(batches) - 1
		}
		batches[position].Verdicts = append(batches[position].Verdicts, verdict)
	}
	return batches
}

// VerdictIDs lists the identifiers of the messages of the verdicts.
func VerdictIDs(verdicts []Verdict) []string {
	ids := make([]string, 0, len(verdicts))
	for index := range verdicts {
		ids = append(ids, verdicts[index].Message.ID)
	}
	return ids
}

// MarkVerdict records on a message the rules that a verdict saw and matched.
func MarkVerdict(message Message, verdict Verdict) Message {
	message.RulesSeen = UnionIDs(message.RulesSeen, verdict.Seen)
	message.RulesMatched = UnionIDs(message.RulesMatched, verdict.Matched)
	return message
}

// UnmarkVerdict removes from a message the rules that a verdict saw and matched.
func UnmarkVerdict(message Message, verdict Verdict) Message {
	for _, name := range verdict.Seen {
		message.RulesSeen = withoutName(message.RulesSeen, name)
	}
	for _, name := range verdict.Matched {
		message.RulesMatched = withoutName(message.RulesMatched, name)
	}
	return message
}

// ForgetRule removes a rule from the rules seen and matched by a message.
func ForgetRule(message Message, name string) Message {
	message.RulesSeen = withoutName(message.RulesSeen, name)
	message.RulesLocal = withoutName(message.RulesLocal, name)
	message.RulesStarted = withoutName(message.RulesStarted, name)
	message.RulesMatched = withoutName(message.RulesMatched, name)
	return message
}

func (r Rule) destination() string {
	index := slices.IndexFunc(r.Actions, moveAction)
	if index < 0 {
		return ""
	}
	return r.Actions[index]
}

// Change is the edit that the rule makes to a message, with its moves.
func (r Rule) Change(labels []Label) Change {
	return r.edit(labels, true)
}

func (r Rule) edit(labels []Label, moves bool) Change {
	var total Change
	for _, token := range r.Actions {
		if !moves && moveAction(token) {
			continue
		}
		total = total.with(actionChange(token, labels))
	}
	return total
}

func (r Rule) localWork() []LocalWork {
	var work []LocalWork
	for _, token := range r.Actions {
		if action, local := ParseLocalAction(token); local {
			work = append(work, LocalWork{Rule: r.Name, Action: action})
		}
	}
	return work
}

// Missing names the labels of the rule that the box does not hold.
func (r Rule) Missing(labels []Label) []string {
	var missing []string
	for _, token := range r.Actions {
		if name := missingLabel(token, labels); name != "" {
			missing = append(missing, name)
		}
	}
	return missing
}

func validRuleAction(token string) bool {
	if isFixedAction(token) {
		return true
	}
	if action, local := ParseLocalAction(token); local {
		return action.Valid()
	}
	kind, name, found := strings.Cut(token, ruleSeparator)
	return found && (kind == ruleLabel || kind == ruleUnlabel) && name != ""
}

func isLocalToken(token string) bool {
	_, local := ParseLocalAction(token)
	return local
}

func isFixedAction(token string) bool {
	_, fixed := fixedChange(token)
	return fixed
}

func fixedChange(token string) (Change, bool) {
	switch token {
	case ruleStar:
		return Change{Add: []string{StarredLabel}}, true
	case ruleUnstar:
		return Change{Remove: []string{StarredLabel}}, true
	case ruleRead:
		return Change{Remove: []string{UnreadLabel}}, true
	case ruleUnread:
		return Change{Add: []string{UnreadLabel}}, true
	case ActionArchive:
		return ArchiveChange(), true
	case ActionTrash:
		return TrashChange(), true
	}
	return Change{}, false
}

func actionChange(token string, labels []Label) Change {
	if action, fixed := fixedChange(token); fixed {
		return action
	}
	if isLocalToken(token) {
		return Change{}
	}
	kind, name, _ := strings.Cut(token, ruleSeparator)
	label, found := ruleLabelOf(labels, name)
	if !found || label.Type != UserLabelType {
		return Change{}
	}
	if kind == ruleUnlabel {
		return Change{Remove: []string{label.ID}}
	}
	return Change{Add: []string{label.ID}}
}

func ruleLabelOf(labels []Label, wanted string) (Label, bool) {
	index := slices.IndexFunc(labels, func(label Label) bool { return label.ID == wanted || label.Name == wanted })
	if index < 0 {
		return Label{}, false
	}
	return labels[index], true
}

func missingLabel(token string, labels []Label) string {
	if isFixedAction(token) || isLocalToken(token) {
		return ""
	}
	_, name, _ := strings.Cut(token, ruleSeparator)
	if _, found := ruleLabelOf(labels, name); found {
		return ""
	}
	return name
}

func moveAction(token string) bool {
	return token == ActionArchive || token == ActionTrash
}

func destinationCount(actions []string) int {
	count := 0
	for _, token := range actions {
		if moveAction(token) {
			count++
		}
	}
	return count
}

func arrived(entry Message) bool {
	for _, labelID := range entry.LabelIDs {
		switch labelID {
		case DraftLabel, SpamLabel, TrashLabel:
			return false
		}
	}
	return !slices.Contains(entry.LabelIDs, SentLabel) || slices.Contains(entry.LabelIDs, InboxLabel)
}

func withoutName(names []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(other string) bool { return other == name })
}
