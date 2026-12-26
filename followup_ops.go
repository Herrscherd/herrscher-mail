package mail

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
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

func followupSet(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	raw, _ := call.Value(paramDelay)
	folder := call.Path(paramFolder).String()
	if !mailbox.ValidMessageID(identifier) {
		return contracts.OperationOutput{}, mailbox.ErrAbsent
	}
	rule, err := followupRuleOf(raw)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	guard := box.guards.of(box.root)
	err = guard.hold(func() error {
		return box.setFollowRule(guard, layout, folder, identifier, rule)
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: followChange{ID: identifier, Delay: mailbox.RuleLabel(rule)}}, nil
}

func (a *account) setFollowRule(guard *mailboxGuard, layout placement, folder, identifier string, rule mailbox.FollowRule) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	return a.storeFollowRule(guard, lib, layout, folder, identifier, rule)
}

func (a *account) storeFollowRule(guard *mailboxGuard, lib *library, layout placement, folder, identifier string, rule mailbox.FollowRule) error {
	message, err := a.followTarget(lib, layout, folder, identifier)
	if err != nil {
		return err
	}
	return a.followUpNow(guard, a.clock(), nil, func(state *mailbox.FollowState) { state.Rules[message.Thread] = rule })
}

func (a *account) followTarget(lib *library, layout placement, folder, identifier string) (mailbox.Message, error) {
	if err := a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
		return mailbox.Message{}, err
	}
	return a.sentByBoxTarget(lib, identifier)
}

func (a *account) sentByBoxTarget(lib *library, identifier string) (mailbox.Message, error) {
	message, err := lib.get(identifier)
	if err != nil {
		return mailbox.Message{}, err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return mailbox.Message{}, err
	}
	if !mailbox.Ownership(selves).SentToOthers(message) {
		return mailbox.Message{}, ErrNotSentByBox
	}
	return message, nil
}

func followups(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	state, err := lib.followState()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	scope, err := box.followScope(lib)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	plan := mailbox.PlanFollowups(lib.list(), state, scope)
	now := box.clock()
	listing := followupsListing{Entries: []followEntry{}, Total: len(plan.Open)}
	for position := range plan.Open {
		if len(listing.Entries) == ListMessages {
			listing.Truncated = true
			break
		}
		listing.Entries = append(listing.Entries, followEntryOf(plan.Open[position], now, state))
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

func followupOperations() []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		followupOperation(),
		followupsOperation(),
	}
}
