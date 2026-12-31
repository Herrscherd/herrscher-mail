package mail

import (
	"bytes"
	"context"
	"errors"

	"github.com/Herrscherd/herrscher-contracts/connector"
	"github.com/Herrscherd/herrscher-rclone-drive/driveapi"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	depositFilesPerPass = 5
	depositBytesPerPass = 2 * mailbox.MaxAttachmentBytes
	pdfType             = "application/pdf"
	keyDepositRetry     = "mail.error.deposit_retry"
)

// ErrDepositRetry reports a drive that did not take a PDF before it was sent: the next pass tries it again.
var ErrDepositRetry = &messageError{text: "the drive did not take a PDF: it is tried again by the next pass", key: keyDepositRetry}

var errNotPDF = errors.New("the content is not a PDF")

func (a *account) depositFiles(ctx context.Context, lib *library, guard *mailboxGuard) error {
	set, err := lib.Deposits()
	if err != nil {
		return err
	}
	if raiseErr := raiseUnreadableDeposits(guard, lib, set); raiseErr != nil {
		return raiseErr
	}
	if linkErr := a.finishDepositLinks(ctx, guard, lib, set); linkErr != nil {
		return linkErr
	}
	due := set.Due(depositFilesPerPass, depositBytesPerPass)
	if len(due) == 0 {
		return nil
	}
	peers, err := a.drivePeers(ctx)
	if err != nil {
		return err
	}
	for _, index := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := a.depositOne(ctx, lib, guard, peers.depositor, set[index]); err != nil {
			return err
		}
	}
	return nil
}

func raiseUnreadableDeposits(guard *mailboxGuard, lib *library, set mailbox.DepositSet) error {
	var failures []error
	for index := range set {
		if set[index].Stage == mailbox.DepositUnreadable {
			failures = append(failures, guard.raise(lib, depositNotice(mailbox.DepositUnreadable, set[index])))
		}
	}
	return errors.Join(failures...)
}

func (a *account) finishDepositLinks(ctx context.Context, guard *mailboxGuard, lib *library, set mailbox.DepositSet) error {
	var failures []error
	for index := range set {
		if set[index].Stage == mailbox.DepositDeposited {
			failures = append(failures, a.linkDeposit(ctx, guard, lib, set[index]))
		}
	}
	return errors.Join(failures...)
}

func (a *account) depositOne(ctx context.Context, lib *library, guard *mailboxGuard, depositor driveapi.Depositor, record mailbox.Deposit) error {
	content, err := a.readDeposit(ctx, lib, record)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return a.markDeposit(guard, lib, record, mailbox.DepositUnreadable)
	}
	name, err := depositFileName(record)
	if err != nil {
		return a.markDeposit(guard, lib, record, mailbox.DepositUnreadable)
	}
	request, err := driveapi.NewDeposit(driveapi.OfferedFolder(), name, int64(len(content)), bytes.NewReader(content))
	if err != nil {
		return a.markDeposit(guard, lib, record, mailbox.DepositUnreadable)
	}
	if stageErr := a.updateDeposit(guard, lib, record, func(current *mailbox.Deposit) {
		current.Stage, current.Deposit = mailbox.DepositDepositing, name.String()
	}); stageErr != nil {
		return stageErr
	}
	var stored driveapi.StoredFile
	called := false
	err = guard.writeRemote(ctx, func() error {
		called = true
		var depositErr error
		stored, depositErr = depositor.Deposit(ctx, request)
		return depositErr
	})
	record.Deposit = name.String()
	switch {
	case err == nil:
		return a.deposited(ctx, guard, lib, record, stored.Ref)
	case !called || errors.Is(err, connector.ErrUnsent):
		return errors.Join(ErrDepositRetry, a.updateDeposit(guard, lib, record, func(current *mailbox.Deposit) {
			current.Stage, current.Deposit = mailbox.DepositWaiting, ""
		}), ctx.Err())
	case ctx.Err() != nil:
		return errors.Join(a.markDeposit(guard, lib, record, mailbox.DepositUnknown), ctx.Err())
	}
	return a.markDeposit(guard, lib, record, mailbox.DepositUnknown)
}

func depositFileName(record mailbox.Deposit) (driveapi.FileName, error) {
	suffix, err := newDraftID()
	if err != nil {
		return driveapi.FileName{}, err
	}
	return driveapi.ParseFileName(mailbox.DepositName(mailbox.PDFDepositName(record.Name), suffix[:depositSuffixLength]))
}

func (a *account) readDeposit(ctx context.Context, lib *library, record mailbox.Deposit) ([]byte, error) {
	message, err := lib.Get(record.Message)
	if err != nil {
		return nil, err
	}
	content, err := a.provider.attachmentContent(ctx, lib, message, mailbox.Attachment{Part: record.Part, Name: record.Name, Type: pdfType, Size: record.Size})
	if err != nil {
		return nil, err
	}
	if !mailbox.IsPDFContent(content.Data) {
		return nil, errNotPDF
	}
	return content.Data, nil
}

func (a *account) deposited(ctx context.Context, guard *mailboxGuard, lib *library, record mailbox.Deposit, ref string) error {
	if err := a.updateDeposit(guard, lib, record, func(current *mailbox.Deposit) {
		current.Stage, current.Ref = mailbox.DepositDeposited, ref
	}); err != nil {
		return err
	}
	record.Stage, record.Ref = mailbox.DepositDeposited, ref
	return a.linkDeposit(ctx, guard, lib, record)
}

func (a *account) linkDeposit(_ context.Context, guard *mailboxGuard, lib *library, record mailbox.Deposit) error {
	target, err := normalizeTarget(linkDrive, a.drive.String()+":"+record.Deposit)
	if err == nil {
		err = guard.hold(func() error {
			if _, writeErr := writeLink(lib, depositMessage(record), linkDrive, target); writeErr != nil {
				return writeErr
			}
			return setDeposit(lib, record, func(current *mailbox.Deposit) { current.Stage = mailbox.DepositDone })
		})
	}
	if err != nil {
		return guard.raise(lib, depositNotice(mailbox.DepositDeposited, record))
	}
	return nil
}

func (a *account) markDeposit(guard *mailboxGuard, lib *library, record mailbox.Deposit, stage mailbox.DepositStage) error {
	if err := a.updateDeposit(guard, lib, record, func(current *mailbox.Deposit) { current.Stage = stage }); err != nil {
		return err
	}
	return guard.raise(lib, depositNotice(stage, record))
}

func (a *account) updateDeposit(guard *mailboxGuard, lib *library, record mailbox.Deposit, change func(*mailbox.Deposit)) error {
	return guard.hold(func() error { return setDeposit(lib, record, change) })
}

func setDeposit(lib *library, record mailbox.Deposit, change func(*mailbox.Deposit)) error {
	set, err := lib.Deposits()
	if err != nil {
		return err
	}
	index := set.Find(record.Message, record.Part)
	if index < 0 {
		return nil
	}
	change(&set[index])
	return lib.SaveDeposits(set)
}

func depositMessage(record mailbox.Deposit) mailbox.Message {
	return mailbox.Message{ID: record.Message, Domains: record.Domains, DomainsCut: record.DomainsCut}
}

func depositNotice(stage mailbox.DepositStage, record mailbox.Deposit) mailbox.Notice {
	kind, key := "unreadable", keyNoticeRuleUnread
	switch stage {
	case mailbox.DepositUnknown:
		kind, key = "unknown", keyNoticeRuleUnk
	case mailbox.DepositDeposited:
		kind, key = "link", keyNoticeRuleLink
	case mailbox.DepositWaiting, mailbox.DepositDepositing, mailbox.DepositDone, mailbox.DepositUnreadable:
	}
	return mailbox.Notice{
		ID:     depositNoticeID(kind, record.Message, record.Part),
		Key:    key,
		Params: map[string]any{paramLinkFile: record.Name, paramNoticeID: record.Message},
	}
}
