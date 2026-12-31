package mail

import (
	"context"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func linkOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	kind, _ := call.Value(paramType)
	raw, _ := call.Value(paramTarget)
	target, err := normalizeTarget(kind, raw)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	var change linkChange
	err = box.onMessageOf(call, func(lib *library, message mailbox.Message) error {
		added, saveErr := writeLink(lib, message, kind, target)
		change = linkChange{ID: message.ID, Type: kind, Target: target, Added: added}
		return saveErr
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: change}, nil
}

func unlinkOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	kind, _ := call.Value(paramType)
	raw, _ := call.Value(paramTarget)
	target, err := normalizeTarget(kind, raw)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	var removal linkRemoval
	err = box.onMessageOf(call, func(lib *library, message mailbox.Message) error {
		removal = linkRemoval{ID: message.ID, Type: kind, Target: target}
		return clearLink(lib, message, kind, target)
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: removal}, nil
}

func linksOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	kind, _ := call.Value(paramType)
	raw, _ := call.Value(paramTarget)
	target, err := linkFilterOf(kind, raw)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Links()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	index := mailbox.VisibleIndex(box.visibleIn(lib))
	held := set.Keep(func(link mailbox.Link) bool {
		_, shown := index[link.Message]
		return shown && (kind == "" || link.Type == kind) && (target == "" || link.Target == target)
	})
	newest := held.Newest()
	listing := linksListing{Entries: []linkEntry{}, Total: len(newest)}
	if len(newest) > ListMessages {
		listing.Truncated = true
		newest = newest[:ListMessages]
	}
	for _, link := range newest {
		listing.Entries = append(listing.Entries, linkEntry{ID: link.Message, Type: link.Type, Target: link.Target, Subject: index[link.Message].Subject})
	}
	return connector.OperationOutput{Data: listing}, nil
}

func linkFilterOf(kind, raw string) (string, error) {
	if kind == "" {
		if raw != "" {
			return "", ErrLinkTypeNeeded
		}
		return "", nil
	}
	if raw == "" {
		if !isLinkType(kind) {
			return "", ErrBadLinkType
		}
		return "", nil
	}
	return normalizeTarget(kind, raw)
}

func linkOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		linkingOperation(operationLink, "mail.op.link", linkOp),
		linkingOperation(operationUnlink, "mail.op.unlink", unlinkOp),
		linksOperation(),
	}
}

func linkingOperation(name, help string, run func(context.Context, *account, connector.OperationCall) (connector.OperationOutput, error)) connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: name, Help: help, Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true},
			{Name: paramType, Help: "mail.param.type", Role: connector.ParamValue, Required: true},
			{Name: paramTarget, Help: "mail.param.target", Role: connector.ParamValue, Required: true},
		},
		MaxDataBytes: messageDataBytes,
	}, run)
}

func linksOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationLinks, Help: "mail.op.links", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params: []connector.OperationParam{
			mailboxParam(),
			{Name: paramType, Help: "mail.param.type", Role: connector.ParamValue},
			{Name: paramTarget, Help: "mail.param.target", Role: connector.ParamValue},
		},
		MaxDataBytes: listDataBytes,
	}, linksOp).WithText(shownText(linksText))
}
