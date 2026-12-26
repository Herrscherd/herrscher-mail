package mail

import (
	"errors"
	"maps"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	followupsFile          = "followups.json"
	keyNoticeFollowup      = "mail.notice.followup"
	keyFollowupsUnreadable = "mail.error.followups_unreadable"
)

// ErrFollowupsUnreadable reports a follow-up file that cannot be read, which is never rebuilt.
var ErrFollowupsUnreadable = &messageError{text: "the file of follow-ups cannot be read: it is kept as it is", key: keyFollowupsUnreadable}

func followupNotice(track mailbox.FollowTrack) noticeEntry {
	return noticeEntry{
		ID:  track.NoticeID(),
		Key: keyNoticeFollowup,
		Params: map[string]any{
			paramTo:      track.Message.To,
			paramSubject: track.Message.Subject,
			paramDelay:   mailbox.DelayLabel(track.Delay),
		},
	}
}

func (l *library) followState() (mailbox.FollowState, error) {
	state := mailbox.NewFollowState()
	found, err := l.ReadJSON(followupsFile, &state)
	if errors.Is(err, disk.ErrCorrupt) {
		return mailbox.NewFollowState(), errors.Join(ErrFollowupsUnreadable, err)
	}
	if err != nil {
		return mailbox.NewFollowState(), err
	}
	if !found {
		return mailbox.NewFollowState(), nil
	}
	state.Normalize()
	return state, nil
}

func (l *library) saveFollowState(state mailbox.FollowState) error {
	return l.WriteJSON(followupsFile, state)
}

func (l *library) updateFollowState(change func(*mailbox.FollowState) bool) error {
	state, err := l.followState()
	if err != nil || !change(&state) {
		return err
	}
	return l.saveFollowState(state)
}

func (l *library) forgetLastSync() error {
	err := l.updateFollowState(func(state *mailbox.FollowState) bool {
		recorded := !state.Synced.IsZero()
		state.Synced = time.Time{}
		return recorded
	})
	if errors.Is(err, ErrFollowupsUnreadable) {
		return nil
	}
	return err
}

func (a *account) followUp(guard *mailboxGuard, now time.Time, report *syncReport) error {
	return guard.hold(func() error { return a.followUpNow(guard, now, report, func(*mailbox.FollowState) {}) })
}

func (a *account) followScope(lib *library) (mailbox.FollowScope, error) {
	selves, err := a.selfAddresses()
	if err != nil {
		return mailbox.FollowScope{}, err
	}
	live, err := a.provider.liveCopies(lib)
	if err != nil {
		return mailbox.FollowScope{}, err
	}
	return mailbox.FollowScope{Own: mailbox.Ownership(selves), Setting: a.followDelay, Excluded: a.exclusions.ExcludesMessage, Live: live}, nil
}

func (a *account) followUpNow(guard *mailboxGuard, now time.Time, report *syncReport, change func(*mailbox.FollowState)) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	scope, err := a.followScope(lib)
	if err != nil {
		return err
	}
	var settlement mailbox.FollowSettlement
	if err := lib.updateFollowState(func(state *mailbox.FollowState) bool {
		change(state)
		messages := lib.List()
		stored := mailbox.SendKeys(messages)
		state.Activate(a.followDelay, now)
		if report.complete() {
			state.RecordSync(report.started)
			state.Prune(stored)
		}
		plan := mailbox.PlanFollowups(messages, *state, scope)
		state.MarkAnswered(plan.Answered)
		settlement = plan.Settle(now, *state, stored, report.complete())
		return true
	}); err != nil {
		return err
	}
	return guard.settleFollowups(lib, settlement)
}

func (g *mailboxGuard) settleFollowups(store *library, settlement mailbox.FollowSettlement) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.updateNotices(func(state *noticeState) bool {
		withdrawn := state.withdrawFollowups(settlement)
		return state.raiseFollowups(settlement.Due) || withdrawn
	})
}

func (s *noticeState) withdrawFollowups(settlement mailbox.FollowSettlement) bool {
	changed := false
	for key, noticeID := range s.Notified {
		if settlement.Current[key] == noticeID || settlement.Unread(key) {
			continue
		}
		s.replace(noticeEntry{ID: noticeID, Withdraw: true})
		delete(s.Notified, key)
		changed = true
	}
	return changed
}

func (s *noticeState) raiseFollowups(due []mailbox.FollowTrack) bool {
	changed := false
	for position := range due {
		key := mailbox.SendKey(due[position].Message)
		if _, notified := s.Notified[key]; notified {
			continue
		}
		if s.Notified == nil {
			s.Notified = make(map[string]string)
		}
		notice := followupNotice(due[position])
		s.replace(notice)
		s.Notified[key] = notice.ID
		changed = true
	}
	return changed
}

func (a *account) followProtected(lib *library) (map[string]time.Time, error) {
	state, err := lib.followState()
	if err != nil {
		return nil, err
	}
	scope, err := a.followScope(lib)
	if err != nil {
		return nil, err
	}
	plan := mailbox.PlanFollowups(lib.List(), state, scope)
	protected := make(map[string]time.Time, len(plan.Open))
	for position := range plan.Open {
		protected[plan.Open[position].Message.ID] = time.Time{}
	}
	return protected, nil
}

func mergeProtected(snoozed, followed map[string]time.Time) map[string]time.Time {
	kept := make(map[string]time.Time, len(snoozed)+len(followed))
	maps.Copy(kept, snoozed)
	maps.Copy(kept, followed)
	return kept
}
