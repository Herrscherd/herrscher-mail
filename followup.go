package mail

import (
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	settingFollowup     = "followup"
	keyBadFollowupDelay = "mail.error.bad_followup_delay"
)

// ErrBadFollowupDelay refuses a follow-up delay that is not a positive span of at most a year.
var ErrBadFollowupDelay = &messageError{text: "the follow-up delay is above zero and at most a year, such as 3d or 72h", key: keyBadFollowupDelay}

type syncReport struct {
	started time.Time
	failed  bool
}

type followEntry struct {
	ID         string    `json:"id"`
	Thread     string    `json:"thread"`
	Recipients string    `json:"recipients"`
	Subject    string    `json:"subject"`
	Sent       time.Time `json:"sent"`
	Delay      string    `json:"delay"`
	Due        time.Time `json:"due"`
	State      string    `json:"state"`
}

type followChange struct {
	ID    string `json:"id"`
	Delay string `json:"delay"`
}

func parseFollowupDelay(raw string) (time.Duration, error) {
	delay, err := mailbox.ParseDelay(raw)
	if err != nil {
		return 0, ErrBadFollowupDelay
	}
	return delay, nil
}

func followupSetting(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	return parseFollowupDelay(raw)
}

func followupRuleOf(raw string) (mailbox.FollowRule, error) {
	rule, err := mailbox.RuleOf(raw)
	if err != nil {
		return mailbox.FollowRule{}, ErrBadFollowupDelay
	}
	return rule, nil
}

func followEntryOf(track mailbox.FollowTrack, now time.Time, state mailbox.FollowState) followEntry {
	return followEntry{
		ID: track.Message.ID, Thread: track.Message.Thread, Recipients: track.Message.To, Subject: track.Message.Subject,
		Sent: track.Message.Date, Delay: mailbox.DelayLabel(track.Delay), Due: track.Due, State: track.StateAt(now, state),
	}
}

func (r *syncReport) complete() bool {
	return r != nil && !r.failed
}
