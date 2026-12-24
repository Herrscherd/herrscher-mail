package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	noticesFile      = "notices.json"
	keyNoticeLate    = "mail.notice.late"
	keyNoticeRefused = "mail.notice.refused"
	keyNoticeUncert  = "mail.notice.uncertain"
	keyNoticeBlocked = "mail.notice.blocked"
	keyNoticeUnread  = "mail.notice.unreadable"
	paramNoticeID    = "id"
)

type noticeEntry struct {
	ID     string         `json:"id"`
	Key    string         `json:"key"`
	Params map[string]any `json:"params,omitempty"`
}

type noticeState struct {
	Pending []noticeEntry `json:"pending"`
	Seen    []string      `json:"seen"`
}

func lateNotice(identifier string) noticeEntry {
	return recordNotice("late:"+identifier, keyNoticeLate, identifier)
}

func refusedNotice(identifier string) noticeEntry {
	return recordNotice("refused:"+identifier, keyNoticeRefused, identifier)
}

func uncertainNotice(identifier string) noticeEntry {
	return recordNotice("uncertain:"+identifier, keyNoticeUncert, identifier)
}

func blockedNotice(identifier string) noticeEntry {
	return recordNotice("blocked:"+identifier, keyNoticeBlocked, identifier)
}

func unreadableNotice(identifier string) noticeEntry {
	return recordNotice("unreadable:"+identifier, keyNoticeUnread, identifier)
}

func recordNotice(id, key, identifier string) noticeEntry {
	return noticeEntry{ID: id, Key: key, Params: map[string]any{paramNoticeID: identifier}}
}

func (l *library) noticeState() (noticeState, error) {
	var state noticeState
	_, err := l.readJSON(noticesFile, &state)
	if errors.Is(err, os.ErrNotExist) {
		return noticeState{}, nil
	}
	return state, err
}

func (l *library) raiseNotice(notice noticeEntry) error {
	state, err := l.noticeState()
	if err != nil {
		return err
	}
	if slices.Contains(state.Seen, notice.ID) || slices.ContainsFunc(state.Pending, func(item noticeEntry) bool { return item.ID == notice.ID }) {
		return nil
	}
	state.Pending = append(state.Pending, notice)
	return l.writeJSON(noticesFile, state)
}

func (l *library) acknowledgeNotices(ids []string) error {
	state, err := l.noticeState()
	if err != nil {
		return err
	}
	var pending []noticeEntry
	for _, item := range state.Pending {
		if slices.Contains(ids, item.ID) {
			state.Seen = append(state.Seen, item.ID)
			continue
		}
		pending = append(pending, item)
	}
	state.Pending = pending
	return l.writeJSON(noticesFile, state)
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
		state, err := draftStore(root).noticeState()
		if err != nil {
			return nil, err
		}
		notices := make([]contracts.OperatorNotice, 0, len(state.Pending))
		for _, item := range state.Pending {
			notices = append(notices, contracts.OperatorNotice{ID: item.ID, Key: item.Key, Params: item.Params})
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
