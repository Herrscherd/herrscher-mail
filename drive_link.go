package mail

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-rclone-drive/driveapi"
)

const (
	keyNoticeLinkRefused = "mail.notice.link_refused"
	keyNoticeLinkUnknown = "mail.notice.link_unknown"
	keyNoticeLinkAccess  = "mail.notice.link_access"
	paramLinkFile        = "file"
	paramLinkAddresses   = "addresses"
	depositSuffixLength  = 8
	driveTimeout         = time.Minute
)

type drivePeers struct {
	depositor driveapi.Depositor
	sharer    driveapi.Sharer
}

type linkFailure struct {
	name    string
	unknown bool
	cause   error
}

func (e *linkFailure) Error() string {
	return "a file sent as a link did not reach the drive"
}

func (e *linkFailure) Unwrap() error {
	return e.cause
}

func (a *account) drivePeers(ctx context.Context) (drivePeers, error) {
	if a.drive.IsZero() {
		return drivePeers{}, ErrDriveUndeclared
	}
	if a.peers == nil {
		return drivePeers{}, ErrDriveAbsent
	}
	peer, err := a.peers.Peer(ctx, a.drive)
	if err != nil {
		return drivePeers{}, driveFailure(err)
	}
	depositor, ok := peer.(driveapi.Depositor)
	if !ok {
		return drivePeers{}, ErrDriveNotOffered
	}
	sharer, ok := peer.(driveapi.Sharer)
	if !ok {
		return drivePeers{}, ErrDriveNoSharing
	}
	return drivePeers{depositor: depositor, sharer: sharer}, nil
}

func driveFailure(err error) error {
	switch {
	case isCancellation(err):
		return err
	case errors.Is(err, connector.ErrPeerAbsent):
		return ErrDriveAbsent
	case errors.Is(err, connector.ErrPeerNotOffered):
		return ErrDriveNotOffered
	case errors.Is(err, connector.ErrPeerNotPermitted):
		return ErrDriveNotPermitted
	case errors.Is(err, connector.ErrSecretMissing):
		return ErrDriveAccess
	default:
		return ErrDriveUnavailable
	}
}

func requestedAddresses(draft mailbox.Draft) []string {
	return slices.Concat(mailbox.AddressesIn(draft.To), mailbox.AddressesIn(draft.Cc))
}

func (o *outbox) driveLinks(ctx context.Context, record mailbox.Outgoing) (mailbox.Outgoing, error) {
	if action, _ := record.NextLink(); action == mailbox.LinkReady {
		return record, nil
	}
	peers, err := o.box.drivePeers(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return record, errors.Join(connector.ErrUnsent, err)
		}
		return record, &linkFailure{name: record.OpenLinkName(), cause: errors.Join(errSendRefused, err)}
	}
	requested := requestedAddresses(record.Draft)
	for {
		action, index := record.NextLink()
		switch action {
		case mailbox.LinkReady:
			return record, nil
		case mailbox.LinkUnsettled:
			return record, &linkFailure{name: record.Links[index].Name, unknown: true, cause: driveapi.ErrOutcomeUnknown}
		case mailbox.LinkDeposit:
			record, err = o.depositLink(ctx, peers.depositor, record, index)
		case mailbox.LinkShare:
			record, err = o.shareLink(ctx, peers.sharer, record, index, requested)
		}
		if err != nil {
			return record, err
		}
	}
}

func (o *outbox) depositLink(ctx context.Context, depositor driveapi.Depositor, record mailbox.Outgoing, index int) (mailbox.Outgoing, error) {
	link := record.Links[index]
	named := link.Name
	failure := func(cause error, unknown bool) error {
		return &linkFailure{name: named, unknown: unknown, cause: cause}
	}
	suffix, err := newDraftID()
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	deposit := mailbox.DepositName(link.Name, suffix[:depositSuffixLength])
	named = deposit
	name, err := driveapi.ParseFileName(deposit)
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	content, err := o.linkContent(record, link.Name)
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	request, err := driveapi.NewDeposit(driveapi.OfferedFolder(), name, int64(len(content)), bytes.NewReader(content))
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	record, err = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
		return current.StartDeposit(index, deposit)
	})
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	var stored driveapi.StoredFile
	called := false
	err = o.guard.writeRemote(ctx, func() error {
		called = true
		var depositErr error
		stored, depositErr = depositor.Deposit(ctx, request)
		return depositErr
	})
	if !called && errors.Is(err, connector.ErrUnsent) {
		record, _ = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing { return current.ResetLink(index) })
		return record, errors.Join(connector.ErrUnsent, err)
	}
	if err != nil {
		unknown := called && (!errors.Is(err, connector.ErrUnsent) || ctx.Err() != nil)
		return record, failure(errors.Join(errSendRefused, err), unknown)
	}
	record, err = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
		return current.FinishDeposit(index, stored.Ref)
	})
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), true)
	}
	return record, nil
}

func (o *outbox) shareLink(ctx context.Context, sharer driveapi.Sharer, record mailbox.Outgoing, index int, requested []string) (mailbox.Outgoing, error) {
	link := record.Links[index]
	failure := func(cause error, unknown bool) error {
		return &linkFailure{name: firstNonEmpty(link.Deposit, link.Name), unknown: unknown, cause: cause}
	}
	file, err := driveapi.NewStoredFile(link.Ref)
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	request, err := driveapi.ParseShareRequest(file, requested)
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	record, err = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
		return current.StartShare(index, requested)
	})
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	var shared driveapi.Shared
	called := false
	err = o.guard.writeRemote(ctx, func() error {
		called = true
		var shareErr error
		shared, shareErr = sharer.Share(ctx, request)
		return shareErr
	})
	if !called && errors.Is(err, connector.ErrUnsent) {
		record, _ = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing { return current.ResetShare(index) })
		return record, errors.Join(connector.ErrUnsent, err)
	}
	if err != nil {
		if called && (!refusedShare(err) || ctx.Err() != nil) {
			return record, failure(errors.Join(errSendRefused, err), true)
		}
		record, _ = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
			return current.NoteGrants(index, grantedAddresses(shared))
		})
		return record, failure(errors.Join(errSendRefused, err), false)
	}
	granted := grantedAddresses(shared)
	if _, linkErr := mailbox.ParseLink(shared.Link); linkErr != nil {
		record, _ = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
			return current.NoteGrants(index, granted)
		})
		return record, failure(errors.Join(errSendRefused, linkErr), false)
	}
	record, err = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
		return current.FinishShare(index, shared.Link, granted)
	})
	if err != nil {
		return record, failure(errors.Join(errSendRefused, err), true)
	}
	return record, nil
}

func refusedShare(err error) bool {
	return errors.Is(err, connector.ErrUnsent) || errors.Is(err, driveapi.ErrSharingUnsupported) || errors.Is(err, driveapi.ErrAddressRefused)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func grantedAddresses(shared driveapi.Shared) []string {
	addresses := make([]string, 0, len(shared.Grants))
	for _, grant := range shared.Grants {
		addresses = append(addresses, grant.Address)
	}
	return addresses
}

func (o *outbox) linkContent(record mailbox.Outgoing, name string) ([]byte, error) {
	for _, item := range record.Draft.Attachments {
		if item.Link && item.Name == name {
			files, err := o.store.ReadAttachments(record.ID, []mailbox.DraftAttachment{item})
			if err != nil {
				return nil, err
			}
			return files[0].Data, nil
		}
	}
	return nil, mailbox.ErrAbsent
}

func (o *outbox) saveLink(record mailbox.Outgoing, change func(mailbox.Outgoing) mailbox.Outgoing) (mailbox.Outgoing, error) {
	var saved mailbox.Outgoing
	err := o.guard.mutate([]string{record.ID}, func() error {
		current, err := o.store.Outgoing(record.ID)
		if err != nil {
			return err
		}
		saved = change(current)
		return o.store.SaveOutgoing(saved)
	})
	if err != nil {
		return record, err
	}
	return saved, nil
}

func (o *outbox) settleAfterDrive(ctx context.Context, record mailbox.Outgoing, cause error) error {
	if record.HasLinks() && unwindable(cause) {
		var unwindErr error
		record, unwindErr = o.unwind(ctx, record)
		cause = errors.Join(cause, unwindErr)
	}
	return o.settle(record, cause)
}

func unwindable(cause error) bool {
	var failure *linkFailure
	return errors.As(cause, &failure) || errors.Is(cause, errSendRefused)
}

func (o *outbox) unwind(ctx context.Context, record mailbox.Outgoing) (mailbox.Outgoing, error) {
	if len(record.Revocations()) == 0 {
		return record, nil
	}
	peers, err := o.box.drivePeers(ctx)
	if err != nil {
		return record, err
	}
	var errs []error
	for index := range record.Links {
		grant, ok := revocationOf(record, index)
		if !ok {
			continue
		}
		file, err := driveapi.NewStoredFile(grant.Ref)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		shared := driveapi.Shared{File: file, Grants: grantsOf(grant.Addresses)}
		err = o.guard.writeRemote(ctx, func() error { return peers.sharer.Unshare(ctx, shared) })
		if err != nil {
			errs = append(errs, err)
			continue
		}
		record, err = o.saveLink(record, func(current mailbox.Outgoing) mailbox.Outgoing {
			return current.WithoutGrants(index, grant.Addresses)
		})
		errs = append(errs, err)
	}
	return record, errors.Join(errs...)
}

func revocationOf(record mailbox.Outgoing, index int) (mailbox.LinkGrant, bool) {
	for _, grant := range record.Revocations() {
		if grant.Ref == record.Links[index].Ref {
			return grant, true
		}
	}
	return mailbox.LinkGrant{}, false
}

func grantsOf(addresses []string) []driveapi.Grant {
	grants := make([]driveapi.Grant, 0, len(addresses))
	for _, address := range addresses {
		grants = append(grants, driveapi.Grant{Address: address})
	}
	return grants
}

func linkNotice(record mailbox.Outgoing, failure *linkFailure) mailbox.Notice {
	kind, key := "refused", keyNoticeLinkRefused
	if failure.unknown {
		kind, key = "unknown", keyNoticeLinkUnknown
	}
	return mailbox.Notice{
		ID:     "link-" + kind + ":" + record.ID + ":" + record.MessageID,
		Key:    key,
		Params: map[string]any{paramLinkFile: failure.name, paramNoticeID: record.ID},
	}
}

func (o *outbox) releaseAccess(record mailbox.Outgoing) (mailbox.Outgoing, error) {
	if len(record.Revocations()) == 0 {
		return record, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), driveTimeout)
	defer cancel()
	released, unwindErr := o.unwind(ctx, record)
	if len(released.Revocations()) == 0 {
		return released, unwindErr
	}
	return released, errors.Join(unwindErr, o.guard.raise(o.store, linkAccessNotice(released)))
}

func linkAccessNotice(record mailbox.Outgoing) mailbox.Notice {
	var files, addresses []string
	for _, grant := range record.Revocations() {
		files = append(files, grant.Ref)
		addresses = appendMissing(addresses, grant.Addresses)
	}
	return mailbox.Notice{
		ID:  "link-access:" + record.ID + ":" + record.MessageID,
		Key: keyNoticeLinkAccess,
		Params: map[string]any{
			paramLinkFile:      strings.Join(files, ", "),
			paramLinkAddresses: strings.Join(addresses, ", "),
			paramNoticeID:      record.ID,
		},
	}
}

func appendMissing(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

func fileAttachments(attachments []mailbox.DraftAttachment) []mailbox.DraftAttachment {
	var files []mailbox.DraftAttachment
	for _, item := range attachments {
		if !item.Link {
			files = append(files, item)
		}
	}
	return files
}
