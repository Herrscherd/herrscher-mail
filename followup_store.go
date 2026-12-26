package mail

import (
	"errors"
	"maps"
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

func (a *account) followUp(guard *mailboxGuard, now time.Time, report *syncReport) error {
	return guard.hold(func() error { return a.followUpNow(guard, now, report) })
}

func (a *account) followUpNow(guard *mailboxGuard, now time.Time, report *syncReport) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return err
	}
	var current map[string]string
	var due []followTrack
	if err := lib.updateFollowState(func(state *followState) bool {
		messages := lib.list()
		state.activate(a.followDelay, now)
		state.recordSync(report)
		state.prune(messages)
		plan := planFollowups(messages, ownership(selves), *state, a.followDelay, a.exclusions.excludesMessage)
		state.markAnswered(plan.answered)
		current, due = plan.noticeIDs(), plan.due(now, *state)
		return true
	}); err != nil {
		return err
	}
	return guard.settleFollowups(lib, current, due)
}

func (g *mailboxGuard) settleFollowups(store *library, current map[string]string, due []followTrack) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.updateNotices(func(state *noticeState) bool {
		withdrawn := state.withdrawFollowups(current)
		return state.raiseFollowups(due) || withdrawn
	})
}

func (s *noticeState) withdrawFollowups(current map[string]string) bool {
	changed := false
	for identifier, noticeID := range s.Notified {
		if current[identifier] == noticeID {
			continue
		}
		s.replace(noticeEntry{ID: noticeID, Withdraw: true})
		delete(s.Notified, identifier)
		changed = true
	}
	return changed
}

func (s *noticeState) raiseFollowups(due []followTrack) bool {
	changed := false
	for position := range due {
		identifier := due[position].message.ID
		if _, notified := s.Notified[identifier]; notified {
			continue
		}
		if s.Notified == nil {
			s.Notified = make(map[string]string)
		}
		notice := followupNotice(due[position])
		s.replace(notice)
		s.Notified[identifier] = notice.ID
		changed = true
	}
	return changed
}

func (a *account) followProtected(lib *library) (map[string]time.Time, error) {
	state, err := lib.followState()
	if err != nil {
		return nil, err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return nil, err
	}
	plan := planFollowups(lib.list(), ownership(selves), state, a.followDelay, a.exclusions.excludesMessage)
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
