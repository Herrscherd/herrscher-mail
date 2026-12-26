package mail

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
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
	keyRulesEmpty       = "mail.rules.empty"
	keyRuleLine         = "mail.rule.line"
	keyRuleMissing      = "mail.rule.missing_label"
	templateRuleName    = "Name"
	textConditions      = "Conditions"
	textActions         = "Actions"
	textLabels          = "Labels"
)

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

func (l *library) rules() ([]mailbox.Rule, error) {
	var stored []mailbox.Rule
	_, err := l.ReadJSON(rulesFile, &stored)
	if errors.Is(err, disk.ErrCorrupt) {
		return nil, ErrRulesUnreadable
	}
	return stored, err
}

func (l *library) saveRules(stored []mailbox.Rule) error {
	if len(stored) == 0 {
		return l.RemoveFile(rulesFile)
	}
	if err := os.MkdirAll(l.Root(), disk.DirMode); err != nil {
		return err
	}
	return l.WriteJSON(rulesFile, stored)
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
	labels, err := lib.Labels()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	for _, token := range actions {
		if refusal := mailbox.CheckRuleAction(token, labels); refusal != nil {
			return contracts.OperationOutput{}, ruleRefusal(refusal)
		}
	}
	rule := mailbox.Rule{Name: name, Created: time.Now().UTC(), Conditions: conditions, Actions: actions}
	err = box.guards.of(box.root).hold(func() error {
		stored, readErr := lib.rules()
		if readErr != nil {
			return readErr
		}
		stored, upsertErr := mailbox.UpsertRule(stored, rule)
		if upsertErr != nil {
			return ruleRefusal(upsertErr)
		}
		return lib.saveRules(stored)
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: viewOf(rule, labels)}, nil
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
		index := slices.IndexFunc(stored, func(existing mailbox.Rule) bool { return existing.Name == name })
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

func namedRule(box *account, call contracts.OperationCall) (mailbox.Rule, error) {
	name, err := ruleNameOf(call)
	if err != nil {
		return mailbox.Rule{}, err
	}
	return ruleNamed(box, name)
}

func ruleNamed(box *account, name string) (mailbox.Rule, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return mailbox.Rule{}, err
	}
	stored, err := lib.rules()
	if err != nil {
		return mailbox.Rule{}, err
	}
	index := slices.IndexFunc(stored, func(existing mailbox.Rule) bool { return existing.Name == name })
	if index < 0 {
		return mailbox.Rule{}, ErrRuleNotFound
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
	labels, err := lib.Labels()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	views := make([]ruleView, 0, len(stored))
	for index := range stored {
		views = append(views, viewOf(stored[index], labels))
	}
	return contracts.OperationOutput{Data: views}, nil
}

func ruleNameOf(call contracts.OperationCall) (string, error) {
	raw, _ := call.Value(paramRuleName)
	name, err := mailbox.ParseRuleName(raw)
	return name, ruleRefusal(err)
}

func ruleActionsOf(call contracts.OperationCall) ([]string, error) {
	raw, _ := call.Value(paramRuleActions)
	actions, err := mailbox.ParseRuleActions(raw)
	return actions, ruleRefusal(err)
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

func ruleRefusal(err error) error {
	switch {
	case errors.Is(err, mailbox.ErrRuleName):
		return ErrBadRuleName
	case errors.Is(err, mailbox.ErrRuleAction):
		return ErrBadRuleAction
	case errors.Is(err, mailbox.ErrRuleNoAction):
		return ErrNoRuleAction
	case errors.Is(err, mailbox.ErrRuleTooManyActions):
		return ErrTooManyRuleActions
	case errors.Is(err, mailbox.ErrRuleUnknownLabel):
		return ErrUnknownLabel
	case errors.Is(err, mailbox.ErrRuleSystemLabel):
		return ErrRuleSystemLabel
	case errors.Is(err, mailbox.ErrRuleFull):
		return ErrTooManyRules
	}
	return err
}

func viewOf(rule mailbox.Rule, labels []mailbox.Label) ruleView {
	return ruleView{Name: rule.Name, Conditions: rule.Conditions, Actions: rule.Actions, Missing: rule.Missing(labels)}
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
