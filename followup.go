package mail

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	settingFollowup     = "followup"
	offValue            = "off"
	followWaiting       = "waiting"
	followUnanswered    = "unanswered"
	followStale         = "stale"
	followDay           = 24 * time.Hour
	maxFollowupDays     = 365
	maxFollowupDelay    = maxFollowupDays * followDay
	keyBadFollowupDelay = "mail.error.bad_followup_delay"
)

var (
	// ErrBadFollowupDelay refuses a follow-up delay that is not a positive span of at most a year.
	ErrBadFollowupDelay = &messageError{text: "the follow-up delay is above zero and at most a year, such as 3d or 72h", key: keyBadFollowupDelay}
	dayDelay            = regexp.MustCompile(`^(\d{1,4})d$`)
)

type followRule struct {
	Off   bool          `json:"off,omitempty"`
	Delay time.Duration `json:"delay,omitempty"`
}

type followState struct {
	Activated time.Time             `json:"activated"`
	Synced    time.Time             `json:"synced"`
	Rules     map[string]followRule `json:"rules"`
	Answered  map[string]bool       `json:"answered"`
}

type syncReport struct {
	started time.Time
	failed  bool
}

type followTrack struct {
	message mailbox.Message
	delay   time.Duration
	due     time.Time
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

type ownership []string

type followScope struct {
	own      ownership
	setting  time.Duration
	excluded func(mailbox.Message) bool
	live     func(mailbox.Message) bool
}

type followPlan struct {
	open     []followTrack
	retired  []followTrack
	answered []string
}

type threadIndex map[string][]mailbox.Message

func parseFollowupDelay(raw string) (time.Duration, error) {
	delay, err := delayOf(strings.TrimSpace(raw))
	if err != nil || delay <= 0 || delay > maxFollowupDelay {
		return 0, ErrBadFollowupDelay
	}
	return delay, nil
}

func delayOf(value string) (time.Duration, error) {
	if match := dayDelay.FindStringSubmatch(value); match != nil {
		days, err := strconv.Atoi(match[1])
		return time.Duration(days) * followDay, err
	}
	return time.ParseDuration(value)
}

func followupSetting(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	return parseFollowupDelay(raw)
}

func followupRuleOf(raw string) (followRule, error) {
	if strings.EqualFold(strings.TrimSpace(raw), offValue) {
		return followRule{Off: true}, nil
	}
	delay, err := parseFollowupDelay(raw)
	return followRule{Delay: delay}, err
}

func delayLabel(delay time.Duration) string {
	switch {
	case delay%followDay == 0:
		return strconv.FormatInt(int64(delay/followDay), 10) + "d"
	case delay%time.Hour == 0:
		return strconv.FormatInt(int64(delay/time.Hour), 10) + "h"
	}
	return delay.String()
}

func followRuleLabel(rule followRule) string {
	if rule.Off {
		return offValue
	}
	return delayLabel(rule.Delay)
}

func (o ownership) has(address string) bool {
	return slices.ContainsFunc(o, func(own string) bool { return strings.EqualFold(own, address) })
}

func (o ownership) sentByBox(message mailbox.Message) bool {
	from, ok := senderAddress(message.From)
	return ok && o.has(from)
}

func (o ownership) sentToOthers(message mailbox.Message) bool {
	if message.Date.IsZero() || !isSent(message) || !o.sentByBox(message) {
		return false
	}
	return slices.ContainsFunc(recipientsOf(message), func(address string) bool { return !o.has(address) })
}

func recipientsOf(message mailbox.Message) []string {
	return slices.Concat(addressesIn(message.To), addressesIn(message.Cc), addressesIn(message.Bcc))
}

func isBounce(message mailbox.Message) bool {
	if message.ContentType == "multipart/report" {
		return true
	}
	address, ok := senderAddress(message.From)
	if !ok {
		return true
	}
	local, _, _ := strings.Cut(strings.ToLower(address), "@")
	return local == "mailer-daemon" || local == "postmaster"
}

func isAutoReply(message mailbox.Message) bool {
	state := strings.ToLower(strings.TrimSpace(message.AutoSubmitted))
	return state != "" && state != "no"
}

func isReplyTo(reply, sent mailbox.Message, own ownership) bool {
	return reply.Thread == sent.Thread && reply.Date.After(sent.Date) && !own.sentByBox(reply) && !reply.HasID(gmailDraft) && !isBounce(reply) && !isAutoReply(reply)
}

func indexThreads(messages []mailbox.Message) threadIndex {
	index := make(threadIndex)
	for position := range messages {
		index[messages[position].Thread] = append(index[messages[position].Thread], messages[position])
	}
	return index
}

func (x threadIndex) answers(track followTrack, own ownership) bool {
	return slices.ContainsFunc(x[track.message.Thread], func(reply mailbox.Message) bool {
		return isReplyTo(reply, track.message, own)
	})
}

func sendKey(message mailbox.Message) string {
	if header := mailbox.FirstMessageID(message.MessageID); header != "" {
		return "m" + mailbox.Fingerprint(header)
	}
	return message.ID
}

func sendKeys(messages []mailbox.Message) map[string]bool {
	keys := make(map[string]bool, len(messages))
	for position := range messages {
		keys[sendKey(messages[position])] = true
	}
	return keys
}

func (t followTrack) noticeID() string {
	return "followup:" + sendKey(t.message) + ":" + strconv.FormatInt(t.due.Unix(), 10)
}

func (t followTrack) entry(now time.Time, state followState) followEntry {
	return followEntry{
		ID: t.message.ID, Thread: t.message.Thread, Recipients: t.message.To, Subject: t.message.Subject,
		Sent: t.message.Date, Delay: delayLabel(t.delay), Due: t.due, State: t.stateAt(now, state),
	}
}

func (t followTrack) stateAt(now time.Time, state followState) string {
	switch {
	case now.Before(t.due):
		return followWaiting
	case state.checked(t.due):
		return followUnanswered
	}
	return followStale
}

func followDelay(rule followRule, ruled bool, sent mailbox.Message, state followState, setting time.Duration) (time.Duration, bool) {
	switch {
	case ruled && rule.Off:
		return 0, false
	case ruled && rule.Delay > 0:
		return rule.Delay, true
	case setting > 0 && !state.Activated.IsZero() && !sent.Date.Before(state.Activated):
		return setting, true
	}
	return 0, false
}

func (s followScope) supersedes(candidate, latest mailbox.Message) bool {
	if order := candidate.Date.Compare(latest.Date); order != 0 {
		return order > 0
	}
	return s.live(candidate) && !s.live(latest)
}

func trackedSends(messages []mailbox.Message, state followState, scope followScope) []followTrack {
	latest := make(map[string]int)
	for position := range messages {
		if !scope.own.sentToOthers(messages[position]) {
			continue
		}
		thread := messages[position].Thread
		if current, found := latest[thread]; found && !scope.supersedes(messages[position], messages[current]) {
			continue
		}
		latest[thread] = position
	}
	var tracks []followTrack
	for thread, position := range latest {
		sent := messages[position]
		rule, ruled := state.Rules[thread]
		if delay, followed := followDelay(rule, ruled, sent, state, scope.setting); followed {
			tracks = append(tracks, followTrack{message: sent, delay: delay, due: sent.Date.Add(delay)})
		}
	}
	slices.SortFunc(tracks, func(a, b followTrack) int {
		return cmp.Or(a.due.Compare(b.due), strings.Compare(a.message.ID, b.message.ID))
	})
	return tracks
}

func planFollowups(messages []mailbox.Message, state followState, scope followScope) followPlan {
	replies := indexThreads(messages)
	var plan followPlan
	tracks := trackedSends(messages, state, scope)
	for position := range tracks {
		track := tracks[position]
		switch {
		case scope.excluded(track.message):
		case state.Answered[sendKey(track.message)] || replies.answers(track, scope.own):
			plan.answered = append(plan.answered, sendKey(track.message))
		case !scope.live(track.message):
			plan.retired = append(plan.retired, track)
		default:
			plan.open = append(plan.open, track)
		}
	}
	return plan
}

func (p followPlan) due(now time.Time, state followState) []followTrack {
	var due []followTrack
	for position := range p.open {
		track := p.open[position]
		if now.Before(track.due) || !state.checked(track.due) {
			continue
		}
		due = append(due, track)
	}
	return due
}

func noticeIDs(tracks []followTrack) map[string]string {
	ids := make(map[string]string, len(tracks))
	for position := range tracks {
		ids[sendKey(tracks[position].message)] = tracks[position].noticeID()
	}
	return ids
}

func (r *syncReport) complete() bool {
	return r != nil && !r.failed
}

func (s *followState) checked(due time.Time) bool {
	return !s.Synced.IsZero() && !s.Synced.Before(due)
}

func (s *followState) activate(setting time.Duration, now time.Time) {
	switch {
	case setting == 0:
		s.Activated = time.Time{}
	case s.Activated.IsZero():
		s.Activated = now
	}
}

func (s *followState) recordSync(report *syncReport) {
	if report.complete() {
		s.Synced = report.started
	}
}

func (s *followState) markAnswered(keys []string) {
	for _, key := range keys {
		s.Answered[key] = true
	}
}

func (s *followState) prune(stored map[string]bool) {
	maps.DeleteFunc(s.Answered, func(key string, _ bool) bool { return !stored[key] })
}
