package mail

import (
	"context"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"
)

func threadOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	message, err := box.message(identifier)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Digests()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	links, err := lib.Links()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	visible := box.visibleIn(lib)
	members := mailbox.InThread(visible, message.Thread)
	listing := threadListing{Thread: message.Thread, Messages: []fullMessage{}, Total: len(members)}
	if len(members) > maxThreadMessages {
		listing.Truncated = true
		members = members[len(members)-maxThreadMessages:]
	}
	for position := range members {
		stored, err := lib.Get(members[position].ID)
		if err != nil {
			return connector.OperationOutput{}, err
		}
		view := full(stored, layout)
		view.Links = linkViewsOf(links, stored.ID)
		listing.Messages = append(listing.Messages, view)
	}
	index := mailbox.VisibleIndex(visible)
	if digest, found := set.Find(message.Thread); found && digest.Holds(index) {
		listing.Digest = digestViewOf(digest, index)
	}
	return connector.OperationOutput{Data: listing}, nil
}

func digestOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	text, _ := call.Value(paramSummary)
	points, _ := call.Value(paramPoints)
	var written digestChange
	err := box.onMessageOf(call, func(lib *library, message mailbox.Message) error {
		digest, err := box.writeDigest(lib, message, text, mailbox.SplitPoints(points))
		written = digestChange{ID: message.ID, Thread: digest.Thread, Covered: len(digest.Covered)}
		return err
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: written}, nil
}

func digestRemoveOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	var removal digestRemoval
	err := box.onMessageOf(call, func(lib *library, message mailbox.Message) error {
		removed, err := clearDigest(lib, message.Thread)
		removal = digestRemoval{ID: message.ID, Removed: removed}
		return err
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: removal}, nil
}

func (a *account) onMessageOf(call connector.OperationCall, change func(lib *library, message mailbox.Message) error) error {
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
		err = a.checkMembers(lib, layout, folder, []string{identifier})
		if err != nil {
			return err
		}
		message, err := lib.Get(identifier)
		if err != nil {
			return err
		}
		return change(lib, message)
	})
}

func digestsOp(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Digests()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	index := mailbox.VisibleIndex(box.visibleIn(lib))
	held := set.Keep(func(digest mailbox.Digest) bool { return digest.Holds(index) })
	mailbox.NewestDigestsFirst(held)
	listing := digestsListing{Entries: []digestEntry{}, Total: len(held)}
	if len(held) > ListMessages {
		listing.Truncated = true
		held = held[:ListMessages]
	}
	for position := range held {
		listing.Entries = append(listing.Entries, digestEntryOf(held[position], index))
	}
	return connector.OperationOutput{Data: listing}, nil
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

func threadOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationThread, Help: "mail.op.thread", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []connector.OperationParam{mailboxParam(), {Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true}},
		MaxDataBytes: threadDataBytes,
	}, threadOp).WithText(threadText)
}

func digestOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationDigest, Help: "mail.op.digest", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true},
			{Name: paramSummary, Help: "mail.param.summary", Role: connector.ParamValue, Required: true},
			{Name: paramPoints, Help: "mail.param.points", Role: connector.ParamValue},
		},
		MaxDataBytes: messageDataBytes,
	}, digestOp)
}

func digestRemoveOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationDigestRemove, Help: "mail.op.digest-remove", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true},
		},
		MaxDataBytes: messageDataBytes,
	}, digestRemoveOp)
}

func digestsOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationDigests, Help: "mail.op.digests", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []connector.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, digestsOp).WithText(digestsText)
}

func digestOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		threadOperation(),
		digestOperation(),
		digestRemoveOperation(),
		digestsOperation(),
	}
}
