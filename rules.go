package mail

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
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

func conditionParams() []connector.OperationParam {
	return []connector.OperationParam{
		{Name: paramQuery, Help: "mail.param.query", Role: connector.ParamValue},
		{Name: paramFrom, Help: "mail.param.search_from", Role: connector.ParamValue},
		choiceParam(paramTo, "mail.param.search_to", false),
		choiceParam(paramUnread, "mail.param.unread", false),
		choiceParam(paramAttachment, "mail.param.attachment", false),
		choiceParam(paramSince, "mail.param.since", false),
		choiceParam(paramUntil, "mail.param.search_until", false),
	}
}

func ruleParams() []connector.OperationParam {
	return []connector.OperationParam{
		mailboxParam(),
		{Name: paramRuleName, Help: "mail.param.rule_name", Role: connector.ParamValue, Required: true},
	}
}

func ruleSetParams() []connector.OperationParam {
	params := []connector.OperationParam{
		mailboxParam(),
		{Name: paramRuleName, Help: "mail.param.rule_name", Role: connector.ParamValue, Required: true},
		{Name: paramRuleActions, Help: "mail.param.rule_actions", Role: connector.ParamValue, Required: true},
	}
	return append(params, conditionParams()...)
}

func (l *library) Rules() ([]mailbox.Rule, error) {
	stored, err := l.Store.Rules()
	if errors.Is(err, disk.ErrCorrupt) {
		return nil, ErrRulesUnreadable
	}
	return stored, err
}

func ruleSet(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	name, err := ruleNameOf(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	actions, err := ruleActionsOf(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	if checkErr := checkLocalActions(box, actions); checkErr != nil {
		return connector.OperationOutput{}, checkErr
	}
	conditions, err := ruleConditionsOf(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	labels, err := lib.Labels()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	for _, token := range actions {
		if refusal := mailbox.CheckRuleAction(token, labels); refusal != nil {
			return connector.OperationOutput{}, ruleRefusal(refusal)
		}
	}
	rule := mailbox.Rule{Name: name, Created: time.Now().UTC(), Conditions: conditions, Actions: actions}
	if refused := box.provider.checkRule(rule.Change(labels)); refused != nil {
		return connector.OperationOutput{}, refused
	}
	err = box.guards.of(box.root).hold(func() error {
		stored, readErr := lib.Rules()
		if readErr != nil {
			return readErr
		}
		stored, upsertErr := mailbox.UpsertRule(stored, rule)
		if upsertErr != nil {
			return ruleRefusal(upsertErr)
		}
		return lib.SaveRules(stored)
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: viewOf(rule, labels)}, nil
}

func checkLocalActions(box *account, actions []string) error {
	for _, token := range actions {
		action, local := mailbox.ParseLocalAction(token)
		switch {
		case !local:
		case action.Kind == mailbox.LocalPDF && box.drive.IsZero():
			return ErrRuleNoDrive
		case action.Kind == mailbox.LocalProject:
			if _, err := normalizeTarget(linkProject, action.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func ruleRemove(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	name, err := ruleNameOf(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	err = box.guards.of(box.root).hold(func() error {
		stored, readErr := lib.Rules()
		if readErr != nil {
			return readErr
		}
		index := slices.IndexFunc(stored, func(existing mailbox.Rule) bool { return existing.Name == name })
		if index < 0 {
			return ErrRuleNotFound
		}
		return errors.Join(lib.SaveRules(slices.Delete(stored, index, index+1)), lib.forgetRule(name))
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: ruleRemoval{Removed: name}}, nil
}

func ruleTest(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	rule, err := namedRule(box, call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	request, err := parseSearch(connector.OperationCall{Values: rule.Conditions})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	found, err := box.lookup(ctx, request)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return found.output(request), nil
}

func namedRule(box *account, call connector.OperationCall) (mailbox.Rule, error) {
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
	stored, err := lib.Rules()
	if err != nil {
		return mailbox.Rule{}, err
	}
	index := slices.IndexFunc(stored, func(existing mailbox.Rule) bool { return existing.Name == name })
	if index < 0 {
		return mailbox.Rule{}, ErrRuleNotFound
	}
	return stored[index], nil
}

func rulesList(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	stored, err := lib.Rules()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	labels, err := lib.Labels()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	views := make([]ruleView, 0, len(stored))
	for index := range stored {
		views = append(views, viewOf(stored[index], labels))
	}
	return connector.OperationOutput{Data: views}, nil
}

func ruleNameOf(call connector.OperationCall) (string, error) {
	raw, _ := call.Value(paramRuleName)
	name, err := mailbox.ParseRuleName(raw)
	return name, ruleRefusal(err)
}

func ruleActionsOf(call connector.OperationCall) ([]string, error) {
	raw, _ := call.Value(paramRuleActions)
	actions, err := mailbox.ParseRuleActions(raw)
	return actions, ruleRefusal(err)
}

func ruleConditionsOf(call connector.OperationCall) (map[string]string, error) {
	conditions := make(map[string]string)
	for _, param := range conditionParams() {
		if value, given := call.Value(param.Name); given && value != "" {
			conditions[param.Name] = value
		}
	}
	if _, err := parseSearch(connector.OperationCall{Values: conditions}); err != nil {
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

func rulesText(view connector.TextView) (string, error) {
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

func (v ruleView) line(view connector.TextView) string {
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

func ruleOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationRules, Help: "mail.op.rules", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, rulesList).WithText(shownText(rulesText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationRuleSet, Help: "mail.op.rule_set", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleSetParams(),
			MaxDataBytes: listDataBytes,
		}, ruleSet),
		connector.NewOperation(connector.OperationSpec{
			Name: operationRuleRemove, Help: "mail.op.rule_remove", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleRemove),
		connector.NewOperation(connector.OperationSpec{
			Name: operationRuleTest, Help: "mail.op.rule_test", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleTest).WithText(shownText(searchText)),
	}
}
