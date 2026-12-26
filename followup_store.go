package mail

import (
	"errors"
	"maps"
	"slices"
	"time"
)

const (
	followupsFile          = "followups.json"
	keyNoticeFollowup      = "mail.notice.followup"
	keyFollowupsUnreadable = "mail.error.followups_unreadable"
)

// ErrFollowupsUnreadable reports a follow-up file that cannot be read, which is never rebuilt.
var ErrFollowupsUnreadable = &messageError{text: "the file of follow-ups cannot be read: it is kept as it is", key: keyFollowupsUnreadable}

func followupNotice(track followTrack) noticeEntry {
	return noticeEntry{
		ID:  track.noticeID(),
		Key: keyNoticeFollowup,
		Params: map[string]any{
			paramTo:      track.message.To,
			paramSubject: track.message.Subject,
			paramDelay:   delayLabel(track.delay),
		},
	}
}

func (l *library) followState() (followState, error) {
	state := emptyFollowState()
	found, err := l.readJSON(followupsFile, &state)
	if errors.Is(err, errCorrupt) {
		return emptyFollowState(), errors.Join(ErrFollowupsUnreadable, err)
	}
	if err != nil {
		return emptyFollowState(), err
	}
	if !found {
		return emptyFollowState(), nil
	}
	state.normalize()
	return state, nil
}

func emptyFollowState() followState {
	return followState{Rules: make(map[string]followRule), Answered: make(map[string]bool)}
}

func (s *followState) normalize() {
	if s.Rules == nil {
		s.Rules = make(map[string]followRule)
	}
	if s.Answered == nil {
		s.Answered = make(map[string]bool)
	}
}

func (l *library) saveFollowState(state followState) error {
	return l.writeJSON(followupsFile, state)
}

func (l *library) updateFollowState(change func(*followState) bool) error {
	state, err := l.followState()
	if err != nil || !change(&state) {
		return err
	}
	return l.saveFollowState(state)
}

func (l *library) forgetLastSync() error {
	err := l.updateFollowState(func(state *followState) bool {
		recorded := !state.Synced.IsZero()
		state.Synced = time.Time{}
		return recorded
	})
	if errors.Is(err, ErrFollowupsUnreadable) {
		return nil
	}
	return err
}

type followSettlement struct {
	current map[string]string
	due     []followTrack
	unread  func(key string) bool
}

func (a *account) followUp(guard *mailboxGuard, now time.Time, report *syncReport) error {
	return guard.hold(func() error { return a.followUpNow(guard, now, report, func(*followState) {}) })
}

func (a *account) followScope(lib *library) (followScope, error) {
	selves, err := a.selfAddresses()
	if err != nil {
		return followScope{}, err
	}
	live, err := a.provider.liveCopies(lib)
	if err != nil {
		return followScope{}, err
	}
	return followScope{own: selves, setting: a.followDelay, excluded: a.exclusions.excludesMessage, live: live}, nil
}

func (a *account) followUpNow(guard *mailboxGuard, now time.Time, report *syncReport, change func(*followState)) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	scope, err := a.followScope(lib)
	if err != nil {
		return err
	}
	var settlement followSettlement
	if err := lib.updateFollowState(func(state *followState) bool {
		change(state)
		messages := lib.list()
		stored := sendKeys(messages)
		state.activate(a.followDelay, now)
		state.recordSync(report)
		if report.complete() {
			state.prune(stored)
		}
		plan := planFollowups(messages, *state, scope)
		state.markAnswered(plan.answered)
		settlement = plan.settle(now, *state, stored, report.complete())
		return true
	}); err != nil {
		return err
	}
	return guard.settleFollowups(lib, settlement)
}

func (p followPlan) settle(now time.Time, state followState, stored map[string]bool, complete bool) followSettlement {
	if complete {
		return followSettlement{current: noticeIDs(p.open), due: p.due(now, state), unread: func(string) bool { return false }}
	}
	return followSettlement{
		current: noticeIDs(slices.Concat(p.open, p.retired)),
		due:     p.due(now, state),
		unread:  func(key string) bool { return !stored[key] },
	}
}

func (g *mailboxGuard) settleFollowups(store *library, settlement followSettlement) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.updateNotices(func(state *noticeState) bool {
		withdrawn := state.withdrawFollowups(settlement)
		return state.raiseFollowups(settlement.due) || withdrawn
	})
}

func (s *noticeState) withdrawFollowups(settlement followSettlement) bool {
	changed := false
	for key, noticeID := range s.Notified {
		if settlement.current[key] == noticeID || settlement.unread(key) {
			continue
		}
		s.replace(noticeEntry{ID: noticeID, Withdraw: true})
		delete(s.Notified, key)
		changed = true
	}
	return changed
}

func (s *noticeState) raiseFollowups(due []followTrack) bool {
	changed := false
	for position := range due {
		key := sendKey(due[position].message)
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
	plan := planFollowups(lib.list(), state, scope)
	protected := make(map[string]time.Time, len(plan.open))
	for position := range plan.open {
		protected[plan.open[position].message.ID] = time.Time{}
	}
	return protected, nil
}

func mergeProtected(snoozed, followed map[string]time.Time) map[string]time.Time {
	kept := make(map[string]time.Time, len(snoozed)+len(followed))
	maps.Copy(kept, snoozed)
	maps.Copy(kept, followed)
	return kept
}
