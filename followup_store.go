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
	return followState{Rules: make(map[string]followRule), Notified: make(map[string]string), Answered: make(map[string]bool)}
}

func (s *followState) normalize() {
	if s.Rules == nil {
		s.Rules = make(map[string]followRule)
	}
	if s.Notified == nil {
		s.Notified = make(map[string]string)
	}
	if s.Answered == nil {
		s.Answered = make(map[string]bool)
	}
}

func (l *library) saveFollowState(state followState) error {
	return l.writeJSON(followupsFile, state)
}

func (l *library) replaceNotice(notice noticeEntry) error {
	state, err := l.noticeState()
	if err != nil {
		return err
	}
	state.Pending = removeNotice(state.Pending, notice.ID)
	state.Pending = append(state.Pending, notice)
	return l.writeJSON(noticesFile, state)
}

func (g *mailboxGuard) replaceNotice(store *library, notice noticeEntry) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.replaceNotice(notice)
}

func forgetLastSync(guard *mailboxGuard, lib *library) error {
	return guard.hold(func() error {
		state, err := lib.followState()
		if errors.Is(err, ErrFollowupsUnreadable) {
			return nil
		}
		if err != nil || state.Synced.IsZero() {
			return err
		}
		state.Synced = time.Time{}
		return lib.saveFollowState(state)
	})
}

func (a *account) followUp(guard *mailboxGuard, now time.Time, report *syncReport) error {
	return guard.hold(func() error { return a.followUpNow(guard, now, report) })
}

func (a *account) followUpNow(guard *mailboxGuard, now time.Time, report *syncReport) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	state, err := lib.followState()
	if err != nil {
		return err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return err
	}
	messages := lib.list()
	state.activate(a.followDelay, now)
	state.recordSync(report)
	state.prune(messages)
	plan := planFollowups(messages, ownership(selves), state, a.followDelay, a.exclusions.excludesMessage)
	state.markAnswered(plan.answered)
	if err := withdrawFollowups(guard, lib, &state, plan.noticeIDs()); err != nil {
		return err
	}
	if err := raiseFollowups(guard, lib, &state, plan, now); err != nil {
		return err
	}
	return lib.saveFollowState(state)
}

func raiseFollowups(guard *mailboxGuard, lib *library, state *followState, plan followPlan, now time.Time) error {
	due := plan.due(now, *state)
	for position := range due {
		notice := followupNotice(due[position])
		if err := guard.replaceNotice(lib, notice); err != nil {
			return err
		}
		state.Notified[due[position].message.ID] = notice.ID
	}
	return nil
}

func withdrawFollowups(guard *mailboxGuard, lib *library, state *followState, current map[string]string) error {
	for identifier, noticeID := range state.Notified {
		if current[identifier] == noticeID {
			continue
		}
		if err := guard.replaceNotice(lib, noticeEntry{ID: noticeID, Withdraw: true}); err != nil {
			return err
		}
		delete(state.Notified, identifier)
	}
	return nil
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
