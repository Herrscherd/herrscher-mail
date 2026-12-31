package mail

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	keyNoticeLate     = "mail.notice.late"
	keyNoticeRefused  = "mail.notice.refused"
	keyNoticeUncert   = "mail.notice.uncertain"
	keyNoticeBlocked  = "mail.notice.blocked"
	keyNoticeUnread   = "mail.notice.unreadable"
	keyNoticeUnbuild  = "mail.notice.unbuildable"
	keyNoticeRules    = "mail.notice.rules_uncertain"
	keyNoticeCopy     = "mail.notice.copy"
	keyNoticeReminder = "mail.notice.reminder_lost"
	paramNoticeUntil  = "until"
	paramNoticeID     = "id"
	paramNoticeRules  = "rules"
	paramNoticeCount  = "count"
	maxNoticeIDs      = 10
)

func lateNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("late", keyNoticeLate, record)
}

func refusedNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("refused", keyNoticeRefused, record)
}

func copyNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("copy", keyNoticeCopy, record)
}

func unbuildableNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("unbuildable", keyNoticeUnbuild, record)
}

func uncertainNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("uncertain", keyNoticeUncert, record)
}

func blockedNotice(record mailbox.Outgoing) mailbox.Notice {
	return attemptNotice("blocked", keyNoticeBlocked, record)
}

func attemptNotice(kind, key string, record mailbox.Outgoing) mailbox.Notice {
	return recordNotice(kind+":"+record.ID+":"+record.MessageID, key, record.ID)
}

func unreadableNotice(identifier string) mailbox.Notice {
	return recordNotice(mailbox.UnreadableNoticeID(identifier), keyNoticeUnread, identifier)
}

func uncertainRulesNotice(verdicts []mailbox.Verdict) mailbox.Notice {
	var names []string
	for index := range verdicts {
		names = mailbox.UnionIDs(names, verdicts[index].Matched)
	}
	ids := mailbox.VerdictIDs(verdicts)
	rules := strings.Join(names, ", ")
	return mailbox.Notice{ID: "rules:" + ids[0] + ":" + rules, Key: keyNoticeRules, Params: map[string]any{
		paramNoticeRules: rules,
		paramNoticeCount: len(ids),
		paramNoticeID:    strings.Join(ids[:min(len(ids), maxNoticeIDs)], ", "),
	}}
}

func recordNotice(id, key, identifier string) mailbox.Notice {
	return mailbox.Notice{ID: id, Key: key, Params: map[string]any{paramNoticeID: identifier}}
}

func (g *mailboxGuard) raiseLostReminder(store *library, identifier string) error {
	snoozes, err := store.Snoozes()
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	until, waiting := snoozes[identifier]
	if err != nil || !waiting {
		return err
	}
	return g.raise(store, mailbox.Notice{ID: "reminder:" + identifier, Key: keyNoticeReminder, Params: map[string]any{
		paramNoticeUntil: until.UTC().Format(time.RFC3339),
	}})
}

func (g *mailboxGuard) raise(store *library, notice mailbox.Notice) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.raiseNotice(notice)
}

func (g *mailboxGuard) pruneSeen(store *library, unreadableNames []string) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.pruneSeen(unreadableNames)
}

func (l *library) updateNotices(change func(*mailbox.NoticeState) bool) error {
	state, err := l.Notices()
	if err != nil || !change(&state) {
		return err
	}
	return l.SaveNotices(state)
}

func (l *library) raiseNotice(notice mailbox.Notice) error {
	return l.updateNotices(func(state *mailbox.NoticeState) bool { return state.Raise(notice) })
}

func (l *library) recordDelivered(pending []mailbox.Notice) error {
	return l.updateNotices(func(state *mailbox.NoticeState) bool { return state.Deliver(pending) })
}

func (l *library) acknowledgeNotices(ids []string) error {
	return l.updateNotices(func(state *mailbox.NoticeState) bool { return state.Acknowledge(ids) })
}

func (l *library) pruneSeen(unreadableNames []string) error {
	return l.updateNotices(func(state *mailbox.NoticeState) bool { return state.PruneSeen(unreadableNames) })
}

func notifyOperator(guards *guardTable) func(context.Context, connector.Config, connector.Secrets) ([]connector.OperatorNotice, error) {
	return func(_ context.Context, config connector.Config, _ connector.Secrets) ([]connector.OperatorNotice, error) {
		if config.Dir == "" {
			return nil, nil
		}
		root := filepath.Join(config.Dir, config.Instance.String())
		guard := guards.of(root)
		guard.noticeMu.Lock()
		defer guard.noticeMu.Unlock()
		store := draftStore(root)
		state, err := store.Notices()
		if err != nil {
			return nil, err
		}
		if err := store.recordDelivered(state.Pending); err != nil {
			return nil, err
		}
		notices := make([]connector.OperatorNotice, 0, len(state.Pending))
		for _, item := range state.Pending {
			notices = append(notices, connector.OperatorNotice{ID: item.ID, Key: item.Key, Params: item.Params, Withdraw: item.Withdraw})
		}
		return notices, nil
	}
}

func acknowledgeOperator(guards *guardTable) func(context.Context, connector.Config, connector.Secrets, []string) error {
	return func(_ context.Context, config connector.Config, _ connector.Secrets, ids []string) error {
		if config.Dir == "" {
			return nil
		}
		root := filepath.Join(config.Dir, config.Instance.String())
		guard := guards.of(root)
		guard.noticeMu.Lock()
		defer guard.noticeMu.Unlock()
		return draftStore(root).acknowledgeNotices(ids)
	}
}
