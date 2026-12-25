package mail

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	operationFollowup     = "followup"
	operationFollowups    = "followups"
	paramDelay            = "delay"
	keyFollowupsEmpty     = "mail.followups.empty"
	keyFollowupsTruncated = "mail.followups.truncated"
	keyNotSentByBox       = "mail.error.not_sent_by_box"
)

// ErrNotSentByBox refuses a follow-up on a message the box did not send to someone else.
var ErrNotSentByBox = &messageError{text: "a follow-up tracks a message the box sent to someone else", key: keyNotSentByBox}

type followupsListing struct {
	Entries   []followEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
	Total     int           `json:"total"`
}

func followupSet(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	raw, _ := call.Value(paramDelay)
	folder := call.Path(paramFolder).String()
	if !validMessageID(identifier) {
		return contracts.OperationOutput{}, ErrNoMessage
	}
	rule, err := followupRuleOf(raw)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	guard := mailbox.guards.of(mailbox.root)
	err = guard.hold(func() error {
		return mailbox.setFollowRule(guard, layout, folder, identifier, rule)
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: followChange{ID: identifier, Delay: followRuleLabel(rule)}}, nil
}

func (a *account) setFollowRule(guard *mailboxGuard, layout placement, folder, identifier string, rule followRule) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	return a.storeFollowRule(guard, lib, layout, folder, identifier, rule)
}

func (a *account) storeFollowRule(guard *mailboxGuard, lib *library, layout placement, folder, identifier string, rule followRule) error {
	message, err := a.followTarget(lib, layout, folder, identifier)
	if err != nil {
		return err
	}
	state, err := lib.followState()
	if err != nil {
		return err
	}
	state.Rules[message.Thread] = rule
	if err := lib.saveFollowState(state); err != nil {
		return err
	}
	return a.followUpNow(guard, a.clock(), nil)
}

func (a *account) followTarget(lib *library, layout placement, folder, identifier string) (Message, error) {
	if err := a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
		return Message{}, err
	}
	return a.sentByBoxTarget(lib, identifier)
}

func (a *account) sentByBoxTarget(lib *library, identifier string) (Message, error) {
	message, err := lib.get(identifier)
	if err != nil {
		return Message{}, err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return Message{}, err
	}
	if !ownership(selves).sentToOthers(message) {
		return Message{}, ErrNotSentByBox
	}
	return message, nil
}

func followups(_ context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	lib, err := mailbox.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	state, err := lib.followState()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	selves, err := mailbox.selfAddresses()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	plan := planFollowups(lib.list(), ownership(selves), state, mailbox.followDelay, mailbox.exclusions.excludesMessage)
	now := mailbox.clock()
	listing := followupsListing{Entries: []followEntry{}, Total: len(plan.open)}
	for position := range plan.open {
		if len(listing.Entries) == ListMessages {
			listing.Truncated = true
			break
		}
		listing.Entries = append(listing.Entries, plan.open[position].entry(now, state))
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func followupsText(view contracts.TextView) (string, error) {
	var listing followupsListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyFollowupsEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for index := range listing.Entries {
		lines = append(lines, followupLine(view, listing.Entries[index]))
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyFollowupsTruncated, map[string]any{"Shown": len(listing.Entries), "Total": listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func followupLine(view contracts.TextView, entry followEntry) string {
	line := entry.ID + "  " + view.Text(followStateKey(entry.State), nil) + "  " + entry.Due.UTC().Format(time.RFC3339)
	if entry.Recipients != "" {
		line += "  " + entry.Recipients
	}
	if entry.Subject != "" {
		line += "  " + entry.Subject
	}
	return line
}

func followStateKey(state string) string {
	return "mail.followup.state." + state
}

func followupOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationFollowup, Help: "mail.op.followup", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []contracts.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: "mail.param.id", Role: contracts.ParamValue, Required: true},
			{Name: paramDelay, Help: "mail.param.delay", Role: contracts.ParamValue, Required: true},
		},
		MaxDataBytes: messageDataBytes,
	}, followupSet)
}

func followupsOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationFollowups, Help: "mail.op.followups", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []contracts.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, followups).WithText(followupsText)
}
