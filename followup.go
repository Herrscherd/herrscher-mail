package mail

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	settingFollowup     = "followup"
	headerAutoSubmitted = "Auto-Submitted"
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
	Notified  map[string]string     `json:"notified"`
	Answered  map[string]bool       `json:"answered"`
}

type syncReport struct {
	started time.Time
	failed  bool
}

type followTrack struct {
	message Message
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

type followPlan struct {
	open     []followTrack
	answered []string
}

type threadIndex map[string][]Message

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

func (o ownership) sentByBox(message Message) bool {
	from, ok := senderAddress(message.From)
	return ok && o.has(from)
}

func (o ownership) sentToOthers(message Message) bool {
	if message.Date.IsZero() || !message.isSent() || !o.sentByBox(message) {
		return false
	}
	return slices.ContainsFunc(recipientsOf(message), func(address string) bool { return !o.has(address) })
}

func recipientsOf(message Message) []string {
	return slices.Concat(addressesIn(message.To), addressesIn(message.Cc), addressesIn(message.Bcc))
}

func isBounce(message Message) bool {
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

func isAutoReply(message Message) bool {
	state := strings.ToLower(strings.TrimSpace(message.AutoSubmitted))
	return state != "" && state != "no"
}

func isReplyTo(reply, sent Message, own ownership) bool {
	return reply.Thread == sent.Thread && reply.Date.After(sent.Date) && !own.sentByBox(reply) && !reply.hasID(gmailDraft) && !isBounce(reply) && !isAutoReply(reply)
}

func indexThreads(messages []Message) threadIndex {
	index := make(threadIndex)
	for position := range messages {
		index[messages[position].Thread] = append(index[messages[position].Thread], messages[position])
	}
	return index
}

func (x threadIndex) answers(track followTrack, own ownership) bool {
	return slices.ContainsFunc(x[track.message.Thread], func(reply Message) bool {
		return isReplyTo(reply, track.message, own)
	})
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

func followDelay(rule followRule, ruled bool, sent Message, state followState, setting time.Duration) (time.Duration, bool) {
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

func ruleCovering(ruled []Message, sent Message, rules map[string]followRule) (followRule, bool) {
	covering := -1
	for position := range ruled {
		if ruled[position].Date.After(sent.Date) {
			continue
		}
		if covering < 0 || ruled[position].Date.After(ruled[covering].Date) {
			covering = position
		}
	}
	if covering < 0 {
		return followRule{}, false
	}
	return rules[ruled[covering].ID], true
}

func trackedSends(messages []Message, own ownership, state followState, setting time.Duration) []followTrack {
	latest := make(map[string]Message)
	ruled := make(map[string][]Message)
	for position := range messages {
		message := messages[position]
		if _, found := state.Rules[message.ID]; found {
			ruled[message.Thread] = append(ruled[message.Thread], message)
		}
		if !own.sentToOthers(message) {
			continue
		}
		if current, found := latest[message.Thread]; found && !message.Date.After(current.Date) {
			continue
		}
		latest[message.Thread] = message
	}
	var tracks []followTrack
	for thread := range latest {
		sent := latest[thread]
		rule, covered := ruleCovering(ruled[thread], sent, state.Rules)
		if delay, followed := followDelay(rule, covered, sent, state, setting); followed {
			tracks = append(tracks, followTrack{message: sent, delay: delay, due: sent.Date.Add(delay)})
		}
	}
	slices.SortFunc(tracks, func(a, b followTrack) int {
		return cmp.Or(a.due.Compare(b.due), strings.Compare(a.message.ID, b.message.ID))
	})
	return tracks
}

func planFollowups(messages []Message, own ownership, state followState, setting time.Duration, excluded func(Message) bool) followPlan {
	replies := indexThreads(messages)
	var plan followPlan
	tracks := trackedSends(messages, own, state, setting)
	for position := range tracks {
		track := tracks[position]
		switch {
		case excluded(track.message):
		case state.Answered[track.message.ID] || replies.answers(track, own):
			plan.answered = append(plan.answered, track.message.ID)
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
		if _, notified := state.Notified[track.message.ID]; notified || now.Before(track.due) || !state.checked(track.due) {
			continue
		}
		due = append(due, track)
	}
	return due
}

func (p followPlan) openIDs() map[string]bool {
	ids := make(map[string]bool, len(p.open))
	for position := range p.open {
		ids[p.open[position].message.ID] = true
	}
	return ids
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
	if report != nil && !report.failed {
		s.Synced = report.started
	}
}

func (s *followState) markAnswered(ids []string) {
	for _, id := range ids {
		s.Answered[id] = true
	}
}

func (s *followState) prune(messages []Message) {
	known := make(map[string]bool, len(messages))
	for index := range messages {
		known[messages[index].ID] = true
	}
	for identifier := range s.Rules {
		if !known[identifier] {
			delete(s.Rules, identifier)
		}
	}
	for identifier := range s.Answered {
		if !known[identifier] {
			delete(s.Answered, identifier)
		}
	}
}
