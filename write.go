package mail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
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

type editResult struct {
	Changed int `json:"changed"`
}

type editPlan func(lib *library, call contracts.OperationCall) (mailbox.Change, error)

func mark(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return box.edit(ctx, call, markEdit)
}

func labelEditOp(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return box.edit(ctx, call, labelEdit)
}

func move(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return box.edit(ctx, call, moveEdit)
}

func snooze(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return box.edit(ctx, call, snoozeEdit(box.clock))
}

func markEdit(_ *library, call contracts.OperationCall) (mailbox.Change, error) {
	choice, _ := call.Value(paramTo)
	switch choice {
	case choiceRead:
		return mailbox.Change{Remove: []string{mailbox.UnreadLabel}}, nil
	case choiceUnread:
		return mailbox.Change{Add: []string{mailbox.UnreadLabel}}, nil
	case choiceStarred:
		return mailbox.Change{Add: []string{mailbox.StarredLabel}}, nil
	case choiceUnstarred:
		return mailbox.Change{Remove: []string{mailbox.StarredLabel}}, nil
	}
	return mailbox.Change{}, ErrBadChoice
}

func labelEdit(lib *library, call contracts.OperationCall) (mailbox.Change, error) {
	wanted, _ := call.Value(paramLabel)
	labels, err := lib.Labels()
	if err != nil {
		return mailbox.Change{}, err
	}
	labelID, found := labelIDOf(labels, wanted)
	if !found {
		return mailbox.Change{}, ErrUnknownLabel
	}
	action, _ := call.Value(paramAction)
	switch action {
	case actionAdd:
		return mailbox.Change{Add: []string{labelID}}, nil
	case actionRemove:
		return mailbox.Change{Remove: []string{labelID}}, nil
	}
	return mailbox.Change{}, ErrBadChoice
}

func labelIDOf(labels []mailbox.Label, wanted string) (string, bool) {
	for _, item := range labels {
		if item.ID == wanted || item.Name == wanted {
			return item.ID, true
		}
	}
	return "", false
}

func moveEdit(_ *library, call contracts.OperationCall) (mailbox.Change, error) {
	destination, _ := call.Value(paramTo)
	edit, known := moveChange(destination)
	if !known {
		return mailbox.Change{}, ErrBadChoice
	}
	return edit, nil
}

func moveChange(destination string) (mailbox.Change, bool) {
	switch destination {
	case mailbox.FolderInbox:
		return mailbox.Change{Add: []string{mailbox.InboxLabel}, Remove: []string{mailbox.TrashLabel, mailbox.SpamLabel}, ClearSnooze: true}, true
	case mailbox.FolderArchive:
		return mailbox.ArchiveChange(mailbox.InboxLabel), true
	case mailbox.FolderTrash:
		return mailbox.TrashChange(mailbox.InboxLabel, mailbox.TrashLabel), true
	case mailbox.FolderSpam:
		return mailbox.Change{Add: []string{mailbox.SpamLabel}, Remove: []string{mailbox.InboxLabel}, ClearSnooze: true}, true
	}
	return mailbox.Change{}, false
}

func snoozeEdit(now func() time.Time) editPlan {
	return func(_ *library, call contracts.OperationCall) (mailbox.Change, error) {
		raw, _ := call.Value(paramUntil)
		until, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return mailbox.Change{}, ErrBadSnoozeDate
		}
		until = until.UTC()
		if !until.After(now()) {
			return mailbox.Change{}, ErrSnoozeNotFuture
		}
		return mailbox.Change{Remove: []string{mailbox.InboxLabel}, Until: until}, nil
	}
}

func requestedIDs(call contracts.OperationCall) ([]string, error) {
	raw, _ := call.Value(paramIDs)
	var ids []string
	for _, field := range strings.Split(raw, ",") {
		identifier := strings.TrimSpace(field)
		if identifier == "" {
			continue
		}
		if !mailbox.ValidMessageID(identifier) {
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
		message, err := lib.Get(identifier)
		if err != nil {
			return err
		}
		if a.exclusions.ExcludesMessage(message) {
			return ErrNoMessage
		}
		if !layout.In(message, folder) {
			return ErrNotInFolder
		}
	}
	return nil
}

func (a *account) edit(ctx context.Context, call contracts.OperationCall, plan editPlan) (contracts.OperationOutput, error) {
	if err := a.refuseWrites(); err != nil {
		return contracts.OperationOutput{}, err
	}
	ids, err := requestedIDs(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	err = a.guards.of(a.root).writeRemote(ctx, func() error { return a.editNow(ctx, call, ids, plan) })
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: editResult{Changed: len(ids)}}, nil
}

func (a *account) editNow(ctx context.Context, call contracts.OperationCall, ids []string, plan editPlan) error {
	folder := call.Path(paramFolder).String()
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	layout, err := a.placementForEdit()
	if err != nil {
		return err
	}
	if !layout.Known(folder) {
		return ErrUnknownFolder
	}
	if folder == mailbox.FolderSnoozed && layout.unreadable != nil {
		return layout.unreadable
	}
	err = a.checkMembers(lib, layout, folder, ids)
	if err != nil {
		return err
	}
	edit, err := plan(lib, call)
	if err != nil {
		return err
	}
	if edit.TouchesSnoozes() {
		if _, snoozeErr := lib.Snoozes(); snoozeErr != nil {
			return errors.Join(contracts.ErrConnectorUnsent, snoozeErr)
		}
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	if edit.Until.IsZero() {
		return a.writeThenApply(ctx, client, ids, edit)
	}
	return a.snooze(ctx, client, lib, ids, edit)
}

func (a *account) writeThenApply(ctx context.Context, client gmailClient, ids []string, edit mailbox.Change) error {
	err := client.batchModify(ctx, modifyRequest{IDs: ids, AddLabelIDs: edit.Add, RemoveLabelIDs: edit.Remove})
	if err != nil {
		return err
	}
	return a.guards.of(a.root).mutate(ids, func() error { return a.applyEdit(ids, edit) })
}

func (a *account) snooze(ctx context.Context, client gmailClient, lib *library, ids []string, edit mailbox.Change) error {
	guard := a.guards.of(a.root)
	prior := make(mailbox.Snoozes)
	err := guard.mutate(ids, func() error {
		return lib.withSnoozes(func(snoozes mailbox.Snoozes) {
			for _, identifier := range ids {
				if previous, waiting := snoozes[identifier]; waiting {
					prior[identifier] = previous
				}
				snoozes[identifier] = edit.Until
			}
		})
	})
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	remoteErr := client.batchModify(ctx, modifyRequest{IDs: ids, AddLabelIDs: edit.Add, RemoveLabelIDs: edit.Remove})
	if remoteErr != nil {
		return errors.Join(remoteErr, guard.mutate(ids, func() error {
			if !definitelyNotApplied(remoteErr) {
				return settleDates(lib, ids, edit)
			}
			return lib.withSnoozes(func(snoozes mailbox.Snoozes) {
				restorePrior(snoozes, ids, prior)
			})
		}))
	}
	return guard.mutate(ids, func() error { return a.applyEdit(ids, edit) })
}

func restorePrior(snoozes mailbox.Snoozes, ids []string, prior mailbox.Snoozes) {
	for _, identifier := range ids {
		if previous, waiting := prior[identifier]; waiting {
			snoozes[identifier] = previous
			continue
		}
		delete(snoozes, identifier)
	}
}

func (a *account) applyEdit(ids []string, edit mailbox.Change) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	applied, labelErr := applyLabels(lib, ids, edit)
	return errors.Join(labelErr, settleDates(lib, applied, edit), lib.dropIndex())
}

func applyLabels(lib *library, ids []string, edit mailbox.Change) ([]string, error) {
	var applied []string
	var failures []error
	for _, identifier := range ids {
		message, err := lib.Get(identifier)
		if errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := lib.Put(mailbox.WithLabels(message, edit.Apply(message.LabelIDs))); err != nil {
			failures = append(failures, err)
			continue
		}
		applied = append(applied, identifier)
	}
	return applied, errors.Join(failures...)
}

func settleDates(lib *library, ids []string, edit mailbox.Change) error {
	switch {
	case !edit.Until.IsZero():
		return lib.withSnoozes(func(snoozes mailbox.Snoozes) {
			for _, identifier := range ids {
				snoozes[identifier] = edit.Until
			}
		})
	case edit.ClearSnooze:
		return lib.forgetSnoozes(ids...)
	}
	return nil
}

func folders(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	messages, err := box.visible()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: mailbox.FolderCounts(messages, layout.Placement)}, nil
}

func writeOperations() []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationMark, Help: "mail.op.mark", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params:       []contracts.OperationParam{mailboxParam(), folderParam(), idsParam(), choiceParam(paramTo, "mail.param.to", true)},
			MaxDataBytes: messageDataBytes,
		}, mark),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationLabel, Help: "mail.op.label", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(), idsParam(),
				{Name: paramLabel, Help: "mail.param.label", Role: contracts.ParamValue, Required: true},
				choiceParam(paramAction, "mail.param.action", true),
			},
			MaxDataBytes: messageDataBytes,
		}, labelEditOp),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationMove, Help: "mail.op.move", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params:       []contracts.OperationParam{mailboxParam(), folderParam(), idsParam(), choiceParam(paramTo, "mail.param.to", true)},
			MaxDataBytes: messageDataBytes,
		}, move),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSnooze, Help: "mail.op.snooze", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(), idsParam(),
				{Name: paramUntil, Help: "mail.param.until", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, snooze),
	}
}
