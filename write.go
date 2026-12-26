package mail

import (
	"cmp"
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

func mark(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return acc.edit(ctx, call, markEdit)
}

func labelEditOp(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return acc.edit(ctx, call, labelEdit)
}

func move(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return acc.edit(ctx, call, moveEdit)
}

func snooze(ctx context.Context, acc *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	return acc.edit(ctx, call, snoozeEdit(acc.clock))
}

func markEdit(_ *library, call contracts.OperationCall) (change, error) {
	choice, _ := call.Value(paramTo)
	switch choice {
	case choiceRead:
		return change{remove: []string{mailbox.UnreadLabel}}, nil
	case choiceUnread:
		return change{add: []string{mailbox.UnreadLabel}}, nil
	case choiceStarred:
		return change{add: []string{mailbox.StarredLabel}}, nil
	case choiceUnstarred:
		return change{remove: []string{mailbox.StarredLabel}}, nil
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

func labelIDOf(labels []mailbox.Label, wanted string) (string, bool) {
	for _, item := range labels {
		if item.ID == wanted || item.Name == wanted {
			return item.ID, true
		}
	}
	return "", false
}

func moveEdit(_ *library, call contracts.OperationCall) (change, error) {
	destination, _ := call.Value(paramTo)
	edit, known := moveChange(destination)
	if !known {
		return change{}, ErrBadChoice
	}
	return edit, nil
}

func moveChange(destination string) (change, bool) {
	switch destination {
	case folderInbox:
		return change{add: []string{gmailInbox}, remove: []string{gmailTrash, gmailSpam}, clearSnooze: true}, true
	case folderArchive:
		return change{remove: []string{gmailInbox}, clearSnooze: true}, true
	case folderTrash:
		return change{add: []string{gmailTrash}, remove: []string{gmailInbox}, clearSnooze: true}, true
	case folderSpam:
		return change{add: []string{gmailSpam}, remove: []string{gmailInbox}, clearSnooze: true}, true
	}
	return change{}, false
}

func (c change) empty() bool {
	return len(c.add) == 0 && len(c.remove) == 0 && !c.touchesSnoozes()
}

func (c change) ids() []string {
	return slices.Concat(c.add, c.remove)
}

func (c change) excluding(identifiers []string) change {
	return change{
		add:         slices.DeleteFunc(slices.Clone(c.add), func(id string) bool { return slices.Contains(identifiers, id) }),
		remove:      slices.DeleteFunc(slices.Clone(c.remove), func(id string) bool { return slices.Contains(identifiers, id) }),
		until:       c.until,
		clearSnooze: c.clearSnooze,
	}
}

func (c change) with(next change) change {
	return change{
		add:         unionIDs(withoutIDs(c.add, next.remove), next.add),
		remove:      unionIDs(withoutIDs(c.remove, next.add), next.remove),
		until:       cmp.Or(next.until, c.until),
		clearSnooze: c.clearSnooze || next.clearSnooze,
	}
}

func withoutIDs(identifiers, dropped []string) []string {
	return slices.DeleteFunc(slices.Clone(identifiers), func(id string) bool { return slices.Contains(dropped, id) })
}

func unionIDs(identifiers, more []string) []string {
	kept := slices.Clone(identifiers)
	for _, identifier := range more {
		if !slices.Contains(kept, identifier) {
			kept = append(kept, identifier)
		}
	}
	return kept
}

func snoozeEdit(now func() time.Time) editPlan {
	return func(_ *library, call contracts.OperationCall) (change, error) {
		raw, _ := call.Value(paramUntil)
		until, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return change{}, ErrBadSnoozeDate
		}
		until = until.UTC()
		if !until.After(now()) {
			return change{}, ErrSnoozeNotFuture
		}
		return change{remove: []string{gmailInbox}, until: until}, nil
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
		message, err := lib.get(identifier)
		if err != nil {
			return err
		}
		if a.exclusions.ExcludesMessage(message) {
			return ErrNoMessage
		}
		if !layout.in(message, folder) {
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
	if !layout.known(folder) {
		return ErrUnknownFolder
	}
	if folder == folderSnoozed && layout.unreadable != nil {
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
	if edit.touchesSnoozes() {
		if _, snoozeErr := lib.snoozeDates(); snoozeErr != nil {
			return errors.Join(contracts.ErrConnectorUnsent, snoozeErr)
		}
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	if edit.until.IsZero() {
		return a.writeThenApply(ctx, client, ids, edit)
	}
	return a.snooze(ctx, client, lib, ids, edit)
}

func (c change) touchesSnoozes() bool {
	return !c.until.IsZero() || c.clearSnooze
}

func (a *account) writeThenApply(ctx context.Context, client gmailClient, ids []string, edit change) error {
	err := client.batchModify(ctx, modifyRequest{IDs: ids, AddLabelIDs: edit.add, RemoveLabelIDs: edit.remove})
	if err != nil {
		return err
	}
	return a.guards.of(a.root).mutate(ids, func() error { return a.applyEdit(ids, edit) })
}

func (a *account) snooze(ctx context.Context, client gmailClient, lib *library, ids []string, edit change) error {
	guard := a.guards.of(a.root)
	prior := make(map[string]time.Time)
	err := guard.mutate(ids, func() error {
		return lib.withSnoozes(func(dates map[string]time.Time) {
			for _, identifier := range ids {
				if previous, waiting := dates[identifier]; waiting {
					prior[identifier] = previous
				}
				dates[identifier] = edit.until
			}
		})
	})
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	remoteErr := client.batchModify(ctx, modifyRequest{IDs: ids, AddLabelIDs: edit.add, RemoveLabelIDs: edit.remove})
	if remoteErr != nil {
		return errors.Join(remoteErr, guard.mutate(ids, func() error {
			if !definitelyNotApplied(remoteErr) {
				return settleDates(lib, ids, edit)
			}
			return lib.withSnoozes(func(dates map[string]time.Time) {
				restorePrior(dates, ids, prior)
			})
		}))
	}
	return guard.mutate(ids, func() error { return a.applyEdit(ids, edit) })
}

func restorePrior(dates map[string]time.Time, ids []string, prior map[string]time.Time) {
	for _, identifier := range ids {
		if previous, waiting := prior[identifier]; waiting {
			dates[identifier] = previous
			continue
		}
		delete(dates, identifier)
	}
}

func (a *account) applyEdit(ids []string, edit change) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	applied, labelErr := applyLabels(lib, ids, edit)
	return errors.Join(labelErr, settleDates(lib, applied, edit), lib.dropIndex())
}

func applyLabels(lib *library, ids []string, edit change) ([]string, error) {
	var applied []string
	var failures []error
	for _, identifier := range ids {
		message, err := lib.get(identifier)
		if errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := lib.put(mailbox.WithLabels(message, edit.apply(message.LabelIDs))); err != nil {
			failures = append(failures, err)
			continue
		}
		applied = append(applied, identifier)
	}
	return applied, errors.Join(failures...)
}

func settleDates(lib *library, ids []string, edit change) error {
	switch {
	case !edit.until.IsZero():
		return lib.withSnoozes(func(dates map[string]time.Time) {
			for _, identifier := range ids {
				dates[identifier] = edit.until
			}
		})
	case edit.clearSnooze:
		return lib.forgetSnoozes(ids...)
	}
	return nil
}

func folders(_ context.Context, acc *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	messages, err := acc.visible()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := acc.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: folderCounts(messages, layout)}, nil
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
