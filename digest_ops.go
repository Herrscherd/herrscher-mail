package mail

import (
	"context"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func threadOp(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	message, err := box.message(identifier)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	set, err := lib.Digests()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	visible := box.exclusions.Keep(lib.List())
	members := mailbox.InThread(visible, message.Thread)
	listing := threadListing{Thread: message.Thread, Messages: []fullMessage{}, Total: len(members)}
	if len(members) > maxThreadMessages {
		listing.Truncated = true
		members = members[len(members)-maxThreadMessages:]
	}
	for position := range members {
		stored, err := lib.Get(members[position].ID)
		if err != nil {
			return contracts.OperationOutput{}, err
		}
		listing.Messages = append(listing.Messages, full(stored, layout))
	}
	index := mailbox.VisibleIndex(visible)
	if digest, found := set.Find(message.Thread); found && digest.Holds(index) {
		listing.Digest = digestViewOf(digest, index)
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func digestOp(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	text, _ := call.Value(paramSummary)
	points, _ := call.Value(paramPoints)
	var written digestChange
	err := box.onThreadOf(call, func(lib *library, message mailbox.Message) error {
		digest, err := box.writeDigest(lib, message, text, mailbox.SplitPoints(points))
		written = digestChange{ID: message.ID, Thread: digest.Thread, Covered: len(digest.Covered)}
		return err
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: written}, nil
}

func digestRemoveOp(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	var removal digestRemoval
	err := box.onThreadOf(call, func(lib *library, message mailbox.Message) error {
		removed, err := clearDigest(lib, message.Thread)
		removal = digestRemoval{ID: message.ID, Removed: removed}
		return err
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: removal}, nil
}

func (a *account) onThreadOf(call contracts.OperationCall, change func(lib *library, message mailbox.Message) error) error {
	identifier, _ := call.Value(paramID)
	folder := call.Path(paramFolder).String()
	if !mailbox.ValidMessageID(identifier) {
		return ErrNoMessage
	}
	layout, err := a.placement()
	if err != nil {
		return err
	}
	if !layout.Known(folder) {
		return ErrUnknownFolder
	}
	return a.guards.of(a.root).hold(func() error {
		lib, err := a.openLibrary()
		if err != nil {
			return err
		}
		if err = a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
			return err
		}
		message, err := lib.Get(identifier)
		if err != nil {
			return err
		}
		return change(lib, message)
	})
}

func digestsOp(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	set, err := lib.Digests()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	index := mailbox.VisibleIndex(box.exclusions.Keep(lib.List()))
	var held []mailbox.Digest
	for _, digest := range set {
		if digest.Holds(index) {
			held = append(held, digest)
		}
	}
	mailbox.NewestDigestsFirst(held)
	listing := digestsListing{Entries: []digestEntry{}, Total: len(held)}
	for _, digest := range held {
		if len(listing.Entries) == ListMessages {
			listing.Truncated = true
			break
		}
		listing.Entries = append(listing.Entries, digestEntryOf(digest, index))
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func digestEntryOf(digest mailbox.Digest, index map[string]mailbox.Message) digestEntry {
	return digestEntry{
		ID:      digest.Last(),
		Thread:  digest.Thread,
		Subject: index[digest.Last()].Subject,
		Written: digest.Written,
		Stale:   digest.Stale(index),
	}
}

func threadOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationThread, Help: "mail.op.thread", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpParamID, Role: contracts.ParamValue, Required: true}},
		MaxDataBytes: threadDataBytes,
	}, threadOp).WithText(threadText)
}

func digestOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationDigest, Help: "mail.op.digest", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []contracts.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: contracts.ParamValue, Required: true},
			{Name: paramSummary, Help: "mail.param.summary", Role: contracts.ParamValue, Required: true},
			{Name: paramPoints, Help: "mail.param.points", Role: contracts.ParamValue},
		},
		MaxDataBytes: messageDataBytes,
	}, digestOp)
}

func digestRemoveOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationDigestRemove, Help: "mail.op.digest-remove", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []contracts.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: contracts.ParamValue, Required: true},
		},
		MaxDataBytes: messageDataBytes,
	}, digestRemoveOp)
}

func digestsOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationDigests, Help: "mail.op.digests", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []contracts.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, digestsOp).WithText(digestsText)
}

func digestOperations() []contracts.Operation[*account] {
	return []contracts.Operation[*account]{
		threadOperation(),
		digestOperation(),
		digestRemoveOperation(),
		digestsOperation(),
	}
}
