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
	index := mailbox.VisibleIndex(visible)
	members := mailbox.InThread(visible, message.Thread)
	listing := threadListing{Thread: message.Thread, Messages: []fullMessage{}, Total: len(members)}
	if len(members) > maxThreadMessages {
		listing.Truncated = true
		members = members[len(members)-maxThreadMessages:]
	}
	for index := range members {
		listing.Messages = append(listing.Messages, full(members[index], layout))
	}
	if digest, found := set.Find(message.Thread); found && digest.Holds(index) {
		listing.Digest = digestViewOf(digest, index)
	}
	return contracts.OperationOutput{Data: listing}, nil
}

func digestOp(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	text, _ := call.Value(paramSummary)
	raw, _ := call.Value(paramPoints)
	folder := call.Path(paramFolder).String()
	if !mailbox.ValidMessageID(identifier) {
		return contracts.OperationOutput{}, ErrNoMessage
	}
	layout, err := box.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.Known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	guard := box.guards.of(box.root)
	var digest mailbox.Digest
	err = guard.hold(func() error {
		lib, openErr := box.openLibrary()
		if openErr != nil {
			return openErr
		}
		digest, err = box.writeDigest(lib, layout, folder, identifier, text, mailbox.SplitPoints(raw))
		return err
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: digestChange{ID: identifier, Thread: digest.Thread, Covered: len(digest.Covered)}}, nil
}

func digestRemoveOp(_ context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	folder := call.Path(paramFolder).String()
	if !mailbox.ValidMessageID(identifier) {
		return contracts.OperationOutput{}, ErrNoMessage
	}
	layout, err := box.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.Known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	guard := box.guards.of(box.root)
	var removed bool
	err = guard.hold(func() error {
		lib, openErr := box.openLibrary()
		if openErr != nil {
			return openErr
		}
		removed, err = box.clearDigest(lib, layout, folder, identifier)
		return err
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: digestRemoval{ID: identifier, Removed: removed}}, nil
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
