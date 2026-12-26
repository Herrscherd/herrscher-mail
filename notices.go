package mail

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	noticesFile      = "notices.json"
	keyNoticeLate    = "mail.notice.late"
	keyNoticeRefused = "mail.notice.refused"
	keyNoticeUncert  = "mail.notice.uncertain"
	keyNoticeBlocked = "mail.notice.blocked"
	keyNoticeUnread  = "mail.notice.unreadable"
	keyNoticeUnbuild = "mail.notice.unbuildable"
	keyNoticeRules   = "mail.notice.rules_uncertain"
	paramNoticeID    = "id"
	paramNoticeRules = "rules"
	paramNoticeCount = "count"
	maxNoticeIDs     = 10
	unreadablePrefix = "unreadable:"
)

type noticeEntry struct {
	ID       string         `json:"id"`
	Key      string         `json:"key"`
	Params   map[string]any `json:"params,omitempty"`
	Withdraw bool           `json:"withdraw,omitempty"`
}

type noticeState struct {
	Pending   []noticeEntry     `json:"pending"`
	Seen      []string          `json:"seen"`
	Delivered map[string]bool   `json:"delivered,omitempty"`
	Notified  map[string]string `json:"notified,omitempty"`
}

func (s *noticeState) replace(notice noticeEntry) {
	s.Pending = append(removeNotice(s.Pending, notice.ID), notice)
}

func (s *noticeState) deliveredAs(item noticeEntry) bool {
	withdraw, delivered := s.Delivered[item.ID]
	return delivered && withdraw == item.Withdraw
}

func removeNotice(pending []noticeEntry, id string) []noticeEntry {
	return slices.DeleteFunc(pending, func(item noticeEntry) bool { return item.ID == id })
}

func lateNotice(record outboxRecord) noticeEntry {
	return attemptNotice("late", keyNoticeLate, record)
}

func refusedNotice(record outboxRecord) noticeEntry {
	return attemptNotice("refused", keyNoticeRefused, record)
}

func unbuildableNotice(record outboxRecord) noticeEntry {
	return attemptNotice("unbuildable", keyNoticeUnbuild, record)
}

func uncertainNotice(record outboxRecord) noticeEntry {
	return attemptNotice("uncertain", keyNoticeUncert, record)
}

func blockedNotice(record outboxRecord) noticeEntry {
	return attemptNotice("blocked", keyNoticeBlocked, record)
}

func attemptNotice(kind, key string, record outboxRecord) noticeEntry {
	return recordNotice(kind+":"+record.ID+":"+record.MessageID, key, record.ID)
}

func unreadableNotice(identifier string) noticeEntry {
	return recordNotice(unreadablePrefix+identifier, keyNoticeUnread, identifier)
}

func uncertainRulesNotice(verdicts []mailbox.Verdict) noticeEntry {
	var names []string
	for index := range verdicts {
		names = mailbox.UnionIDs(names, verdicts[index].Matched)
	}
	ids := mailbox.VerdictIDs(verdicts)
	rules := strings.Join(names, ", ")
	return noticeEntry{ID: "rules:" + ids[0] + ":" + rules, Key: keyNoticeRules, Params: map[string]any{
		paramNoticeRules: rules,
		paramNoticeCount: len(ids),
		paramNoticeID:    strings.Join(ids[:min(len(ids), maxNoticeIDs)], ", "),
	}}
}

func recordNotice(id, key, identifier string) noticeEntry {
	return noticeEntry{ID: id, Key: key, Params: map[string]any{paramNoticeID: identifier}}
}

func (g *mailboxGuard) raise(store *library, notice noticeEntry) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.raiseNotice(notice)
}

func (g *mailboxGuard) pruneSeen(store *library, unreadableNames []string) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.pruneSeen(unreadableNames)
}

func (l *library) noticeState() (noticeState, error) {
	var state noticeState
	_, err := l.ReadJSON(noticesFile, &state)
	if errors.Is(err, os.ErrNotExist) {
		return noticeState{}, nil
	}
	return state, err
}

func (l *library) updateNotices(change func(*noticeState) bool) error {
	state, err := l.noticeState()
	if err != nil || !change(&state) {
		return err
	}
	return l.WriteJSON(noticesFile, state)
}

func (l *library) raiseNotice(notice noticeEntry) error {
	return l.updateNotices(func(state *noticeState) bool {
		if slices.Contains(state.Seen, notice.ID) || slices.ContainsFunc(state.Pending, func(item noticeEntry) bool { return item.ID == notice.ID }) {
			return false
		}
		state.Pending = append(state.Pending, notice)
		return true
	})
}

func (l *library) recordDelivered(pending []noticeEntry) error {
	delivered := make(map[string]bool, len(pending))
	for index := range pending {
		delivered[pending[index].ID] = pending[index].Withdraw
	}
	return l.updateNotices(func(state *noticeState) bool {
		if maps.Equal(delivered, state.Delivered) {
			return false
		}
		state.Delivered = delivered
		return true
	})
}

func (l *library) acknowledgeNotices(ids []string) error {
	return l.updateNotices(func(state *noticeState) bool {
		var pending []noticeEntry
		for _, item := range state.Pending {
			if slices.Contains(ids, item.ID) && state.deliveredAs(item) {
				if strings.HasPrefix(item.ID, unreadablePrefix) {
					state.Seen = append(state.Seen, item.ID)
				}
				continue
			}
			pending = append(pending, item)
		}
		cleared := len(pending) != len(state.Pending)
		state.Pending = pending
		return cleared
	})
}

func (l *library) pruneSeen(unreadableNames []string) error {
	live := make([]string, 0, len(unreadableNames))
	for _, name := range unreadableNames {
		live = append(live, unreadablePrefix+name)
	}
	return l.updateNotices(func(state *noticeState) bool {
		kept := slices.DeleteFunc(slices.Clone(state.Seen), func(id string) bool { return !slices.Contains(live, id) })
		pruned := len(kept) != len(state.Seen)
		state.Seen = kept
		return pruned
	})
}

func notifyOperator(guards *guardTable) func(context.Context, contracts.ConnectorConfig, contracts.ConnectorSecrets) ([]contracts.OperatorNotice, error) {
	return func(_ context.Context, config contracts.ConnectorConfig, _ contracts.ConnectorSecrets) ([]contracts.OperatorNotice, error) {
		if config.Dir == "" {
			return nil, nil
		}
		root := filepath.Join(config.Dir, config.Instance.String())
		guard := guards.of(root)
		guard.noticeMu.Lock()
		defer guard.noticeMu.Unlock()
		store := draftStore(root)
		state, err := store.noticeState()
		if err != nil {
			return nil, err
		}
		if err := store.recordDelivered(state.Pending); err != nil {
			return nil, err
		}
		notices := make([]contracts.OperatorNotice, 0, len(state.Pending))
		for _, item := range state.Pending {
			notices = append(notices, contracts.OperatorNotice{ID: item.ID, Key: item.Key, Params: item.Params, Withdraw: item.Withdraw})
		}
		return notices, nil
	}
}

func acknowledgeOperator(guards *guardTable) func(context.Context, contracts.ConnectorConfig, contracts.ConnectorSecrets, []string) error {
	return func(_ context.Context, config contracts.ConnectorConfig, _ contracts.ConnectorSecrets, ids []string) error {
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
