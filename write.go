package mail

import (
	"context"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	maxBatchIDs = 100

	choiceRead      = "read"
	choiceUnread    = "unread"
	choiceStarred   = "starred"
	choiceUnstarred = "unstarred"
	actionAdd       = "add"
	actionRemove    = "remove"
)

type change struct {
	add         []string
	remove      []string
	until       time.Time
	clearSnooze bool
}

func (c change) apply(labelIDs []string) []string {
	kept := slices.DeleteFunc(slices.Clone(labelIDs), func(labelID string) bool {
		return slices.Contains(c.remove, labelID)
	})
	for _, labelID := range c.add {
		if !slices.Contains(kept, labelID) {
			kept = append(kept, labelID)
		}
	}
	return kept
}

type editResult struct {
	Changed int `json:"changed"`
}

type editPlan func(lib *library, call contracts.OperationCall) (change, error)

func mark(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return mailbox.edit(ctx, call, markEdit)
}

func labelEditOp(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return mailbox.edit(ctx, call, labelEdit)
}

func move(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return mailbox.edit(ctx, call, moveEdit)
}

func snooze(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return mailbox.edit(ctx, call, snoozeEdit)
}

func markEdit(_ *library, call contracts.OperationCall) (change, error) {
	choice, _ := call.Value(paramTo)
	switch choice {
	case choiceRead:
		return change{remove: []string{gmailUnread}}, nil
	case choiceUnread:
		return change{add: []string{gmailUnread}}, nil
	case choiceStarred:
		return change{add: []string{gmailStarred}}, nil
	case choiceUnstarred:
		return change{remove: []string{gmailStarred}}, nil
	}
	return change{}, ErrBadChoice
}

func labelEdit(lib *library, call contracts.OperationCall) (change, error) {
	wanted, _ := call.Value(paramLabel)
	labels, err := lib.labels()
	if err != nil {
		return change{}, err
	}
	labelID, found := labelIDOf(labels, wanted)
	if !found {
		return change{}, ErrUnknownLabel
	}
	action, _ := call.Value(paramAction)
	switch action {
	case actionAdd:
		return change{add: []string{labelID}}, nil
	case actionRemove:
		return change{remove: []string{labelID}}, nil
	}
	return change{}, ErrBadChoice
}

func labelIDOf(labels []Label, wanted string) (string, bool) {
	for _, item := range labels {
		if item.ID == wanted || item.Name == wanted {
			return item.ID, true
		}
	}
	return "", false
}

func moveEdit(_ *library, call contracts.OperationCall) (change, error) {
	destination, _ := call.Value(paramTo)
	switch destination {
	case folderInbox:
		return change{add: []string{gmailInbox}, remove: []string{gmailTrash, gmailSpam}, clearSnooze: true}, nil
	case folderArchive:
		return change{remove: []string{gmailInbox}, clearSnooze: true}, nil
	case folderTrash:
		return change{add: []string{gmailTrash}, remove: []string{gmailInbox}, clearSnooze: true}, nil
	case folderSpam:
		return change{add: []string{gmailSpam}, remove: []string{gmailInbox}, clearSnooze: true}, nil
	}
	return change{}, ErrBadChoice
}

func snoozeEdit(_ *library, call contracts.OperationCall) (change, error) {
	raw, _ := call.Value(paramUntil)
	until, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return change{}, ErrBadSnoozeDate
	}
	until = until.UTC()
	if !until.After(time.Now()) {
		return change{}, ErrSnoozeNotFuture
	}
	return change{remove: []string{gmailInbox}, until: until}, nil
}

func requestedIDs(call contracts.OperationCall) ([]string, error) {
	raw, _ := call.Value(paramIDs)
	var ids []string
	for _, field := range strings.Split(raw, ",") {
		identifier := strings.TrimSpace(field)
		if identifier == "" {
			continue
		}
		if !validMessageID(identifier) {
			return nil, ErrNoMessage
		}
		if !slices.Contains(ids, identifier) {
			ids = append(ids, identifier)
		}
	}
	switch {
	case len(ids) == 0:
		return nil, ErrNoIDs
	case len(ids) > maxBatchIDs:
		return nil, ErrTooManyIDs
	}
	return ids, nil
}

func (a *account) checkMembers(lib *library, layout placement, folder string, ids []string) error {
	for _, identifier := range ids {
		message, err := lib.get(identifier)
		if err != nil {
			return err
		}
		if a.exclusions.excludesMessage(message) {
			return ErrNoMessage
		}
		if !layout.in(message, folder) {
			return ErrNotInFolder
		}
	}
	return nil
}

func (a *account) edit(ctx context.Context, call contracts.OperationCall, plan editPlan) (contracts.OperationOutput, error) {
	ids, err := requestedIDs(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	folder := call.Path(paramFolder).String()
	lib, err := openLibrary(a.root)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := a.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	err = a.checkMembers(lib, layout, folder, ids)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	edit, err := plan(lib, call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	err = client.batchModify(ctx, modifyRequest{IDs: ids, AddLabelIDs: edit.add, RemoveLabelIDs: edit.remove})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	err = a.guards.of(a.root).mutate(ids, func() error { return a.applyEdit(ids, edit) })
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: len(ids)}}, nil
}

func (a *account) applyEdit(ids []string, edit change) error {
	lib, err := openLibrary(a.root)
	if err != nil {
		return err
	}
	for _, identifier := range ids {
		message, err := lib.get(identifier)
		if err != nil {
			return err
		}
		if err := lib.put(withLabels(message, edit.apply(message.LabelIDs))); err != nil {
			return err
		}
		if err := settleSnooze(lib, identifier, edit); err != nil {
			return err
		}
	}
	return lib.dropIndex()
}

func settleSnooze(lib *library, identifier string, edit change) error {
	if !edit.until.IsZero() {
		return lib.setSnooze(identifier, edit.until)
	}
	if edit.clearSnooze {
		return lib.forgetSnooze(identifier)
	}
	return nil
}

func folders(_ context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	messages, err := mailbox.visible()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: folderCounts(messages, layout)}, nil
}
