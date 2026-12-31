package mail

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	operationUntriaged    = "untriaged"
	operationTriage       = "triage"
	operationToReply      = "to-reply"
	paramReason           = "reason"
	keyBadTriage          = "mail.error.bad_triage"
	keyUntriagedEmpty     = "mail.untriaged.empty"
	keyUntriagedTruncated = "mail.untriaged.truncated"
	keyToReplyEmpty       = "mail.to_reply.empty"
	keyToReplyTruncated   = "mail.to_reply.truncated"
)

// ErrBadTriage refuses a decision whose answer is neither reply nor none, or whose reason is not one line of at most 300 bytes.
var ErrBadTriage = &messageError{
	text:   fmt.Sprintf("the answer is reply or none, and the reason is one line of at most %d bytes", mailbox.MaxPointBytes),
	key:    keyBadTriage,
	params: map[string]any{"ReasonBytes": mailbox.MaxPointBytes},
}

type triageEntry struct {
	ID       string    `json:"id"`
	Thread   string    `json:"thread"`
	From     string    `json:"from"`
	Subject  string    `json:"subject"`
	Received time.Time `json:"received"`
}

type untriagedListing struct {
	Entries   []triageEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
	Total     int           `json:"total"`
}

type replyEntry struct {
	triageEntry

	Age    string `json:"age"`
	Reason string `json:"reason,omitempty"`
}

type toReplyListing struct {
	Entries   []replyEntry `json:"entries"`
	Truncated bool         `json:"truncated"`
	Total     int          `json:"total"`
}

type triageChange struct {
	ID string `json:"id"`
	As string `json:"as"`
}

func triageEntryOf(message mailbox.Message) triageEntry {
	return triageEntry{ID: message.ID, Thread: message.Thread, From: message.From, Subject: message.Subject, Received: message.Date}
}

func untriagedOp(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Triage()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	own, err := box.selfAddresses()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	ownership := mailbox.Ownership(own)
	decided := make(map[string]bool, len(set))
	for _, decision := range set {
		decided[decision.ID] = true
	}
	var waiting []mailbox.Message
	visible := box.visibleIn(lib)
	for index := range visible {
		if layout.In(visible[index], mailbox.FolderInbox) && !ownership.SentByBox(visible[index]) && !decided[visible[index].ID] {
			waiting = append(waiting, visible[index])
		}
	}
	mailbox.NewestFirst(waiting)
	listing := untriagedListing{Entries: []triageEntry{}, Total: len(waiting)}
	for index := range waiting {
		if len(listing.Entries) == ListMessages {
			listing.Truncated = true
			break
		}
		listing.Entries = append(listing.Entries, triageEntryOf(waiting[index]))
	}
	return connector.OperationOutput{Data: listing}, nil
}

func toReplyOp(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Triage()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	own, err := box.selfAddresses()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	visible := box.visibleIn(lib)
	index := mailbox.VisibleIndex(visible)
	threads := make(map[string][]mailbox.Message)
	for index := range visible {
		threads[visible[index].Thread] = append(threads[visible[index].Thread], visible[index])
	}
	ownership := mailbox.Ownership(own)
	var waiting []mailbox.Triage
	for _, decision := range set {
		message, found := index[decision.ID]
		if decision.Answer == mailbox.AnswerReply && found && !ownership.AnsweredBy(threads[message.Thread], message) {
			waiting = append(waiting, decision)
		}
	}
	slices.SortFunc(waiting, func(a, b mailbox.Triage) int {
		return cmp.Or(index[a.ID].Date.Compare(index[b.ID].Date), strings.Compare(a.ID, b.ID))
	})
	now := box.clock()
	listing := toReplyListing{Entries: []replyEntry{}, Total: len(waiting)}
	for _, decision := range waiting {
		if len(listing.Entries) == ListMessages {
			listing.Truncated = true
			break
		}
		message := index[decision.ID]
		listing.Entries = append(listing.Entries, replyEntry{triageEntry: triageEntryOf(message), Age: ageLabel(now.Sub(message.Date)), Reason: decision.Reason})
	}
	return connector.OperationOutput{Data: listing}, nil
}

func ageLabel(age time.Duration) string {
	return strconv.FormatInt(max(int64(age/time.Hour), 0), 10) + "h"
}

func triageOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	answer, _ := call.Value(paramAs)
	reason, _ := call.Value(paramReason)
	folder := call.Path(paramFolder).String()
	if !mailbox.ValidMessageID(identifier) {
		return connector.OperationOutput{}, ErrNoMessage
	}
	decision, ok := mailbox.NewTriage(identifier, answer, reason, box.clock())
	if !ok {
		return connector.OperationOutput{}, ErrBadTriage
	}
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	if !layout.Known(folder) {
		return connector.OperationOutput{}, ErrUnknownFolder
	}
	err = box.guards.of(box.root).hold(func() error { return box.decideNow(layout, folder, decision) })
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: triageChange{ID: identifier, As: decision.Answer}}, nil
}

func (a *account) decideNow(layout placement, folder string, decision mailbox.Triage) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	if memberErr := a.checkMembers(lib, layout, folder, []string{decision.ID}); memberErr != nil {
		return memberErr
	}
	return storeDecision(lib, decision)
}

func untriagedText(view connector.TextView) (string, error) {
	var listing untriagedListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyUntriagedEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for _, entry := range listing.Entries {
		lines = append(lines, entry.ID+"  "+entry.Received.UTC().Format(time.RFC3339)+"  "+entry.From+"  "+entry.Subject)
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyUntriagedTruncated, map[string]any{textShown: len(listing.Entries), textTotal: listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func toReplyText(view connector.TextView) (string, error) {
	var listing toReplyListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyToReplyEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for _, entry := range listing.Entries {
		lines = append(lines, entry.ID+"  "+entry.Age+"  "+entry.From+"  "+entry.Subject+"  "+entry.Reason)
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyToReplyTruncated, map[string]any{textShown: len(listing.Entries), textTotal: listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func untriagedOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationUntriaged, Help: "mail.op.untriaged", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []connector.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, untriagedOp).WithText(untriagedText)
}

func triageOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationTriage, Help: "mail.op.triage", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true},
			choiceParam(paramAs, "mail.param.triage_as", true),
			choiceParam(paramReason, "mail.param.reason", false),
		},
		MaxDataBytes: messageDataBytes,
	}, triageOp)
}

func toReplyOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationToReply, Help: "mail.op.to-reply", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []connector.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, toReplyOp).WithText(toReplyText)
}

func triageOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		untriagedOperation(),
		triageOperation(),
		toReplyOperation(),
	}
}
