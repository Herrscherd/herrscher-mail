package mail

import (
	"errors"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	keyNoticeFollowup      = "mail.notice.followup"
	keyFollowupsUnreadable = "mail.error.followups_unreadable"
)

// ErrFollowupsUnreadable reports a follow-up file that cannot be read, which is never rebuilt.
var ErrFollowupsUnreadable = &messageError{text: "the file of follow-ups cannot be read: it is kept as it is", key: keyFollowupsUnreadable}

func followupNotice(track mailbox.FollowTrack) mailbox.Notice {
	return mailbox.Notice{
		ID:  track.NoticeID(),
		Key: keyNoticeFollowup,
		Params: map[string]any{
			paramTo:      track.Message.To,
			paramSubject: track.Message.Subject,
			paramDelay:   mailbox.DelayLabel(track.Delay),
		},
	}
}

func (l *library) Followups() (mailbox.FollowState, error) {
	state, err := l.Store.Followups()
	if errors.Is(err, disk.ErrCorrupt) {
		return mailbox.NewFollowState(), errors.Join(ErrFollowupsUnreadable, err)
	}
	return state, err
}

func (l *library) updateFollowState(change func(*mailbox.FollowState) bool) error {
	state, err := l.Followups()
	if err != nil || !change(&state) {
		return err
	}
	return l.SaveFollowups(state)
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
	return store.updateNotices(func(state *mailbox.NoticeState) bool {
		withdrawn := state.WithdrawFollowups(settlement)
		return state.RaiseFollowups(settlement.Due, followupNotice) || withdrawn
	})
}

func (a *account) followProtected(lib *library) (mailbox.Protected, error) {
	state, err := lib.Followups()
	if err != nil {
		return nil, err
	}
	scope, err := a.followScope(lib)
	if err != nil {
		return nil, err
	}
	plan := mailbox.PlanFollowups(lib.List(), state, scope)
	protected := make(mailbox.Protected, len(plan.Open))
	for position := range plan.Open {
		protected.Protect(plan.Open[position].Message.ID)
	}
	return protected, nil
}
