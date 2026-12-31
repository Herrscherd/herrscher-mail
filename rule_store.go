package mail

import (
	"errors"
	"slices"
	"strings"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	keyMembersUnread    = "mail.error.members_unreadable"
	keyDepositsUnread   = "mail.error.deposits_unreadable"
	keyGroupsFull       = "mail.error.groups_full"
	keyDepositsFull     = "mail.error.deposits_full"
	keyRuleNoDrive      = "mail.error.rule_no_drive"
	keyNoticeRuleAction = "mail.notice.rule_action"
	keyNoticeRuleUnk    = "mail.notice.rule_file_unknown"
	keyNoticeRuleUnread = "mail.notice.rule_file_unreadable"
	keyNoticeRuleLink   = "mail.notice.rule_file_link"
	ruleFileNoticeHead  = "rule-file-"
	ruleActionNotice    = "rule-action:"
	paramRule           = "rule"
)

// ErrMembersUnreadable reports a file of groups that cannot be read, which is never rebuilt.
var ErrMembersUnreadable = &messageError{text: "the file of groups cannot be read: it is kept as it is", key: keyMembersUnread}

// ErrDepositsUnreadable reports a file of PDF records that cannot be read, which is never rebuilt.
var ErrDepositsUnreadable = &messageError{text: "the file of PDF records cannot be read: it is kept as it is", key: keyDepositsUnread}

// ErrGroupsFull refuses a group past the bound of groups in the box.
var ErrGroupsFull = &messageError{text: "the box holds at most 50 groups", key: keyGroupsFull}

// ErrDepositsFull refuses a PDF while as many as the box keeps track of still wait for the drive.
var ErrDepositsFull = &messageError{text: "500 PDF files already wait for the drive", key: keyDepositsFull}

// ErrRuleNoDrive refuses a rule that files PDFs while the drive setting names no drive.
var ErrRuleNoDrive = &messageError{text: "a rule that files PDFs needs a drive: set the drive setting", key: keyRuleNoDrive}

func (l *library) Members() (mailbox.MemberSet, error) {
	set, err := l.Store.Members()
	if err != nil {
		return nil, ErrMembersUnreadable
	}
	return set, nil
}

func (l *library) Deposits() (mailbox.DepositSet, error) {
	set, err := l.Store.Deposits()
	if err != nil {
		return nil, ErrDepositsUnreadable
	}
	return set, nil
}

func addMember(lib *library, group string, message mailbox.Message) error {
	set, err := lib.Members()
	if err != nil {
		return err
	}
	if set.Find(group, message.ID) >= 0 {
		return nil
	}
	if !set.HasRoom(group) {
		return ErrGroupsFull
	}
	member := mailbox.Member{
		Group: group, Message: message.ID, From: message.From, Subject: message.Subject, Date: message.Date,
		Unread: message.Unread, Domains: message.Domains, DomainsCut: message.DomainsCut,
	}
	return lib.SaveMembers(set.File(member))
}

func queueDeposits(lib *library, message mailbox.Message) error {
	set, err := lib.Deposits()
	if err != nil {
		return err
	}
	changed := false
	for _, part := range message.Attachments {
		if !mailbox.IsPDFType(part.Type) || set.Find(message.ID, part.Part) >= 0 {
			continue
		}
		if set, err = roomForDeposit(lib, set); err != nil {
			return err
		}
		set = append(set, mailbox.Deposit{
			Message: message.ID, Part: part.Part, Name: part.Name, Size: part.Size, Stage: mailbox.DepositWaiting,
			Domains: message.Domains, DomainsCut: message.DomainsCut,
		})
		changed = true
	}
	if !changed {
		return nil
	}
	return lib.SaveDeposits(set)
}

func roomForDeposit(lib *library, set mailbox.DepositSet) (mailbox.DepositSet, error) {
	if len(set) < mailbox.MaxDeposits {
		return set, nil
	}
	notices, err := lib.Notices()
	if err != nil {
		return nil, err
	}
	roomy, found := set.Room(func(deposit mailbox.Deposit) bool {
		return slices.ContainsFunc(notices.Pending, func(notice mailbox.Notice) bool { return namesDeposit(notice, deposit) })
	})
	if !found {
		return nil, ErrDepositsFull
	}
	return roomy, nil
}

func depositNoticeID(kind, message, part string) string {
	return ruleFileNoticeHead + kind + ":" + message + ":" + part
}

func (a *account) eraseExcludedMembers(lib *library) error {
	set, err := lib.Members()
	if err != nil {
		return err
	}
	kept := set.Keep(func(member mailbox.Member) bool { return !member.ExcludedBy(a.exclusions) })
	if len(kept) == len(set) {
		return nil
	}
	return lib.SaveMembers(kept)
}

func (a *account) eraseExcludedDeposits(guard *mailboxGuard, lib *library) error {
	set, err := lib.Deposits()
	if err != nil {
		return err
	}
	kept := set.Keep(func(deposit mailbox.Deposit) bool { return !deposit.ExcludedBy(a.exclusions) })
	if len(kept) == len(set) {
		return nil
	}
	var erased []mailbox.Deposit
	for index := range set {
		deposit := set[index]
		if !slices.ContainsFunc(kept, func(other mailbox.Deposit) bool {
			return other.Message == deposit.Message && other.Part == deposit.Part
		}) {
			erased = append(erased, deposit)
		}
	}
	guard.noticeMu.Lock()
	defer guard.noticeMu.Unlock()
	return errors.Join(lib.SaveDeposits(kept), lib.updateNotices(func(state *mailbox.NoticeState) bool {
		return dropDepositNotices(state, erased)
	}))
}

func dropDepositNotices(state *mailbox.NoticeState, erased []mailbox.Deposit) bool {
	before := len(state.Pending)
	state.Pending = slices.DeleteFunc(state.Pending, func(notice mailbox.Notice) bool {
		named := slices.ContainsFunc(erased, func(deposit mailbox.Deposit) bool { return namesDeposit(notice, deposit) })
		if named {
			delete(state.Delivered, notice.ID)
		}
		return named
	})
	return len(state.Pending) != before
}

func namesDeposit(notice mailbox.Notice, deposit mailbox.Deposit) bool {
	return strings.HasPrefix(notice.ID, ruleFileNoticeHead) && strings.HasSuffix(notice.ID, ":"+deposit.Message+":"+deposit.Part)
}

func ruleActionNoticeFor(rule string) mailbox.Notice {
	return mailbox.Notice{ID: ruleActionNotice + rule, Key: keyNoticeRuleAction, Params: map[string]any{paramRule: rule}}
}
