package mail

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	rulesFile           = "rules.json"
	operationRules      = "rules"
	operationRuleSet    = "rule-set"
	operationRuleRemove = "rule-remove"
	operationRuleTest   = "rule-test"
	paramRuleName       = "name"
	paramRuleActions    = "actions"
	paramGroup          = "group"
	maxRules            = 50
	maxRuleActions      = 5
	ruleLabel           = "label"
	ruleUnlabel         = "unlabel"
	ruleSeparator       = ":"
	keyRulesEmpty       = "mail.rules.empty"
	keyRuleLine         = "mail.rule.line"
	keyRuleMissing      = "mail.rule.missing_label"
	templateRuleName    = "Name"
	textConditions      = "Conditions"
	textActions         = "Actions"
	textLabels          = "Labels"
)

var ruleNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type storedRule struct {
	Name       string            `json:"name"`
	Created    time.Time         `json:"created"`
	Conditions map[string]string `json:"conditions"`
	Actions    []string          `json:"actions"`
}

type ruleView struct {
	Name       string            `json:"name"`
	Conditions map[string]string `json:"conditions"`
	Actions    []string          `json:"actions"`
	Missing    []string          `json:"missing,omitempty"`
}

type ruleRemoval struct {
	Removed string `json:"removed"`
}

func conditionParams() []contracts.OperationParam {
	return []contracts.OperationParam{
		{Name: paramQuery, Help: "mail.param.query", Role: contracts.ParamValue},
		{Name: paramFrom, Help: "mail.param.search_from", Role: contracts.ParamValue},
		choiceParam(paramTo, "mail.param.search_to", false),
		choiceParam(paramUnread, "mail.param.unread", false),
		choiceParam(paramAttachment, "mail.param.attachment", false),
		choiceParam(paramSince, "mail.param.since", false),
		choiceParam(paramUntil, "mail.param.search_until", false),
	}
}

func ruleParams() []contracts.OperationParam {
	return []contracts.OperationParam{
		mailboxParam(),
		{Name: paramRuleName, Help: "mail.param.rule_name", Role: contracts.ParamValue, Required: true},
	}
}

func ruleSetParams() []contracts.OperationParam {
	params := []contracts.OperationParam{
		mailboxParam(),
		{Name: paramRuleName, Help: "mail.param.rule_name", Role: contracts.ParamValue, Required: true},
		{Name: paramRuleActions, Help: "mail.param.rule_actions", Role: contracts.ParamValue, Required: true},
	}
	return append(params, conditionParams()...)
}

func (l *library) rules() ([]storedRule, error) {
	var stored []storedRule
	_, err := l.readJSON(rulesFile, &stored)
	if errors.Is(err, errCorrupt) {
		return nil, ErrRulesUnreadable
	}
	return stored, err
}

func (l *library) saveRules(stored []storedRule) error {
	if len(stored) == 0 {
		return l.removeFile(rulesFile)
	}
	if err := os.MkdirAll(l.root, storeDirMode); err != nil {
		return err
	}
	return l.writeJSON(rulesFile, stored)
}

func ruleSet(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := box.refuseWrites(); err != nil {
		return contracts.OperationOutput{}, err
	}
	name, err := ruleNameOf(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	actions, err := ruleActionsOf(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	conditions, err := ruleConditionsOf(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	labels, err := lib.labels()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	for _, token := range actions {
		if refusal := checkRuleAction(token, labels); refusal != nil {
			return contracts.OperationOutput{}, refusal
		}
	}
	rule := storedRule{Name: name, Created: time.Now().UTC(), Conditions: conditions, Actions: actions}
	err = box.guards.of(box.root).hold(func() error {
		stored, readErr := lib.rules()
		if readErr != nil {
			return readErr
		}
		stored, upsertErr := upsertRule(stored, rule)
		if upsertErr != nil {
			return upsertErr
		}
		return lib.saveRules(stored)
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: rule.view(labels)}, nil
}

func upsertRule(stored []storedRule, rule storedRule) ([]storedRule, error) {
	index := slices.IndexFunc(stored, func(existing storedRule) bool { return existing.Name == rule.Name })
	if index >= 0 {
		rule.Created = stored[index].Created
		stored[index] = rule
		return stored, nil
	}
	if len(stored) >= maxRules {
		return nil, ErrTooManyRules
	}
	return append(stored, rule), nil
}

func ruleRemove(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	if err := box.refuseWrites(); err != nil {
		return contracts.OperationOutput{}, err
	}
	name, err := ruleNameOf(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	err = box.guards.of(box.root).hold(func() error {
		stored, readErr := lib.rules()
		if readErr != nil {
			return readErr
		}
		index := slices.IndexFunc(stored, func(existing storedRule) bool { return existing.Name == name })
		if index < 0 {
			return ErrRuleNotFound
		}
		return errors.Join(lib.saveRules(slices.Delete(stored, index, index+1)), lib.forgetRule(name))
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: ruleRemoval{Removed: name}}, nil
}

func ruleTest(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	rule, err := namedRule(box, call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	request, err := parseSearch(contracts.OperationCall{Values: rule.Conditions})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	found, err := box.lookup(ctx, request)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return found.output(request), nil
}

func namedRule(box *account, call contracts.OperationCall) (storedRule, error) {
	name, err := ruleNameOf(call)
	if err != nil {
		return storedRule{}, err
	}
	return ruleNamed(box, name)
}

func ruleNamed(box *account, name string) (storedRule, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return storedRule{}, err
	}
	stored, err := lib.rules()
	if err != nil {
		return storedRule{}, err
	}
	index := slices.IndexFunc(stored, func(existing storedRule) bool { return existing.Name == name })
	if index < 0 {
		return storedRule{}, ErrRuleNotFound
	}
	return stored[index], nil
}

func rulesList(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	stored, err := lib.rules()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	labels, err := lib.labels()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	views := make([]ruleView, 0, len(stored))
	for _, rule := range stored {
		views = append(views, rule.view(labels))
	}
	return contracts.OperationOutput{Data: views}, nil
}

func ruleNameOf(call contracts.OperationCall) (string, error) {
	name, _ := call.Value(paramRuleName)
	if !ruleNamePattern.MatchString(name) {
		return "", ErrBadRuleName
	}
	return name, nil
}

func ruleActionsOf(call contracts.OperationCall) ([]string, error) {
	raw, _ := call.Value(paramRuleActions)
	var actions []string
	for _, field := range strings.Split(raw, ",") {
		token := strings.TrimSpace(field)
		if token == "" {
			continue
		}
		if !validRuleAction(token) {
			return nil, ErrBadRuleAction
		}
		actions = append(actions, token)
	}
	switch {
	case len(actions) == 0:
		return nil, ErrNoRuleAction
	case len(actions) > maxRuleActions:
		return nil, ErrTooManyRuleActions
	case destinationCount(actions) > 1:
		return nil, ErrBadRuleAction
	}
	return actions, nil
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

func moveAction(token string) bool {
	return token == folderArchive || token == folderTrash
}

func ruleConditionsOf(call contracts.OperationCall) (map[string]string, error) {
	conditions := make(map[string]string)
	for _, param := range conditionParams() {
		if value, given := call.Value(param.Name); given && value != "" {
			conditions[param.Name] = value
		}
	}
	if _, err := parseSearch(contracts.OperationCall{Values: conditions}); err != nil {
		return nil, err
	}
	return conditions, nil
}

func validRuleAction(token string) bool {
	if _, fixed := fixedAction(token); fixed {
		return true
	}
	kind, name, found := strings.Cut(token, ruleSeparator)
	return found && (kind == ruleLabel || kind == ruleUnlabel) && name != ""
}

func fixedAction(token string) (mailbox.Change, bool) {
	switch token {
	case "star":
		return mailbox.Change{Add: []string{mailbox.StarredLabel}}, true
	case "unstar":
		return mailbox.Change{Remove: []string{mailbox.StarredLabel}}, true
	case "read":
		return mailbox.Change{Remove: []string{mailbox.UnreadLabel}}, true
	case "unread":
		return mailbox.Change{Add: []string{mailbox.UnreadLabel}}, true
	case "archive":
		return moveChange(folderArchive)
	case "trash":
		return moveChange(folderTrash)
	}
	return mailbox.Change{}, false
}

func checkRuleAction(token string, labels []mailbox.Label) error {
	if _, fixed := fixedAction(token); fixed {
		return nil
	}
	_, name, _ := strings.Cut(token, ruleSeparator)
	label, found := ruleLabelOf(labels, name)
	switch {
	case !found:
		return ErrUnknownLabel
	case label.Type != labelTypeUser:
		return ErrRuleSystemLabel
	}
	return nil
}

func actionChange(token string, labels []mailbox.Label) mailbox.Change {
	if action, fixed := fixedAction(token); fixed {
		return action
	}
	kind, name, _ := strings.Cut(token, ruleSeparator)
	label, found := ruleLabelOf(labels, name)
	if !found || label.Type != labelTypeUser {
		return mailbox.Change{}
	}
	if kind == ruleUnlabel {
		return mailbox.Change{Remove: []string{label.ID}}
	}
	return mailbox.Change{Add: []string{label.ID}}
}

func ruleLabelOf(labels []mailbox.Label, wanted string) (mailbox.Label, bool) {
	index := slices.IndexFunc(labels, func(label mailbox.Label) bool { return label.ID == wanted || label.Name == wanted })
	if index < 0 {
		return mailbox.Label{}, false
	}
	return labels[index], true
}

func missingLabel(token string, labels []mailbox.Label) string {
	if _, fixed := fixedAction(token); fixed {
		return ""
	}
	_, name, _ := strings.Cut(token, ruleSeparator)
	if _, found := ruleLabelOf(labels, name); found {
		return ""
	}
	return name
}

func (r storedRule) destination() string {
	index := slices.IndexFunc(r.Actions, moveAction)
	if index < 0 {
		return ""
	}
	return r.Actions[index]
}

func (r storedRule) edit(labels []mailbox.Label, moves bool) mailbox.Change {
	var total mailbox.Change
	for _, token := range r.Actions {
		if !moves && moveAction(token) {
			continue
		}
		total = total.With(actionChange(token, labels))
	}
	return total
}

func (r storedRule) view(labels []mailbox.Label) ruleView {
	var missing []string
	for _, token := range r.Actions {
		if name := missingLabel(token, labels); name != "" {
			missing = append(missing, name)
		}
	}
	return ruleView{Name: r.Name, Conditions: r.Conditions, Actions: r.Actions, Missing: missing}
}

func rulesText(view contracts.TextView) (string, error) {
	var found []ruleView
	if err := json.Unmarshal(view.Data, &found); err != nil {
		return "", err
	}
	if len(found) == 0 {
		return view.Text(keyRulesEmpty, map[string]any{templateMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(found))
	for index := range found {
		lines = append(lines, found[index].line(view))
	}
	return strings.Join(lines, "\n"), nil
}

func (v ruleView) line(view contracts.TextView) string {
	line := view.Text(keyRuleLine, map[string]any{
		templateRuleName: v.Name,
		textConditions:   conditionsLine(v.Conditions),
		textActions:      strings.Join(v.Actions, ", "),
	})
	if len(v.Missing) == 0 {
		return line
	}
	return line + "\n    " + view.Text(keyRuleMissing, map[string]any{textLabels: strings.Join(v.Missing, ", ")})
}

func conditionsLine(conditions map[string]string) string {
	keys := make([]string, 0, len(conditions))
	for key := range conditions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+conditions[key])
	}
	return strings.Join(parts, " ")
}

func ruleOperations() []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRules, Help: "mail.op.rules", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, rulesList).WithText(rulesText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleSet, Help: "mail.op.rule_set", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleSetParams(),
			MaxDataBytes: listDataBytes,
		}, ruleSet),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleRemove, Help: "mail.op.rule_remove", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleRemove),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleTest, Help: "mail.op.rule_test", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleTest).WithText(searchText),
	}
}
