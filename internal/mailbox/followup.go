package mailbox

import (
	"cmp"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Follow-up states, the day span and the rule value that switches a thread off.
const (
	StateWaiting    = "waiting"
	StateUnanswered = "unanswered"
	StateStale      = "stale"
	Day             = 24 * time.Hour
	MaxDelay        = 365 * Day
	OffValue        = "off"
)

var (
	errBadDelay = errors.New("the follow-up delay is not a positive span of at most a year")
	dayDelay    = regexp.MustCompile(`^(\d{1,4})d$`)
)

// FollowRule is the delay of a thread, or its switch off.
type FollowRule struct {
	Off   bool          `json:"off,omitempty"`
	Delay time.Duration `json:"delay,omitempty"`
}

// FollowState is the follow-up memory of a box: its activation, last sync, thread rules and answered sends.
type FollowState struct {
	Activated time.Time             `json:"activated"`
	Synced    time.Time             `json:"synced"`
	Rules     map[string]FollowRule `json:"rules"`
	Answered  map[string]bool       `json:"answered"`
}

// FollowTrack is a sent message whose reply is awaited, with its delay and due time.
type FollowTrack struct {
	Message Message
	Delay   time.Duration
	Due     time.Time
}

// FollowScope is what a plan reads: the box addresses, the setting, and the exclusion and liveness tests.
type FollowScope struct {
	Own      Ownership
	Setting  time.Duration
	Excluded func(Message) bool
	Live     func(Message) bool
}

// FollowPlan splits the tracked sends into open, retired and answered ones.
type FollowPlan struct {
	Open     []FollowTrack
	retired  []FollowTrack
	Answered []string
}

// FollowSettlement is what a pass writes back to the notices.
type FollowSettlement struct {
	Current  map[string]string
	Due      []FollowTrack
	stored   map[string]bool
	complete bool
}

type threadIndex map[string][]Message

// ParseDelay reads a delay such as 3d or 72h, positive and at most a year.
func ParseDelay(raw string) (time.Duration, error) {
	delay, err := delayOf(strings.TrimSpace(raw))
	if err != nil || delay <= 0 || delay > MaxDelay {
		return 0, errBadDelay
	}
	return delay, nil
}

func delayOf(value string) (time.Duration, error) {
	if match := dayDelay.FindStringSubmatch(value); match != nil {
		days, err := strconv.Atoi(match[1])
		return time.Duration(days) * Day, err
	}
	return time.ParseDuration(value)
}

// RuleOf reads a thread rule: off, or a delay.
func RuleOf(raw string) (FollowRule, error) {
	if strings.EqualFold(strings.TrimSpace(raw), OffValue) {
		return FollowRule{Off: true}, nil
	}
	delay, err := ParseDelay(raw)
	return FollowRule{Delay: delay}, err
}

// DelayLabel writes a delay in days or hours.
func DelayLabel(delay time.Duration) string {
	switch {
	case delay%Day == 0:
		return strconv.FormatInt(int64(delay/Day), 10) + "d"
	case delay%time.Hour == 0:
		return strconv.FormatInt(int64(delay/time.Hour), 10) + "h"
	}
	return delay.String()
}

// RuleLabel writes a thread rule as the operator typed it.
func RuleLabel(rule FollowRule) string {
	if rule.Off {
		return OffValue
	}
	return DelayLabel(rule.Delay)
}

func isBounce(message Message) bool {
	if message.ContentType == "multipart/report" {
		return true
	}
	address, ok := SenderAddress(message.From)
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

// followsIn reports whether a message of the thread of sent is dated after it and is not a draft.
func followsIn(reply, sent Message) bool {
	return reply.Thread == sent.Thread && reply.Date.After(sent.Date) && !reply.HasID(DraftLabel)
}

func isReplyTo(reply, sent Message, own Ownership) bool {
	return followsIn(reply, sent) && !own.SentByBox(reply) && !isBounce(reply) && !isAutoReply(reply)
}

func indexThreads(messages []Message) threadIndex {
	index := make(threadIndex)
	for position := range messages {
		index[messages[position].Thread] = append(index[messages[position].Thread], messages[position])
	}
	return index
}

func (x threadIndex) answers(track FollowTrack, own Ownership) bool {
	return slices.ContainsFunc(x[track.Message.Thread], func(reply Message) bool {
		return isReplyTo(reply, track.Message, own)
	})
}

// SendKey identifies a sent message across the passes.
func SendKey(message Message) string {
	if header := FirstMessageID(message.MessageID); header != "" {
		return "m" + Fingerprint(header)
	}
	return message.ID
}

// SendKeys collects the send keys of messages.
func SendKeys(messages []Message) map[string]bool {
	keys := make(map[string]bool, len(messages))
	for position := range messages {
		keys[SendKey(messages[position])] = true
	}
	return keys
}

// NoticeID identifies the notice of a due track.
func (t FollowTrack) NoticeID() string {
	return "followup:" + SendKey(t.Message) + ":" + strconv.FormatInt(t.Due.Unix(), 10)
}

// StateAt names the state of a track at an instant.
func (t FollowTrack) StateAt(now time.Time, state FollowState) string {
	switch {
	case now.Before(t.Due):
		return StateWaiting
	case state.checked(t.Due):
		return StateUnanswered
	}
	return StateStale
}

func followDelay(rule FollowRule, ruled bool, sent Message, state FollowState, setting time.Duration) (time.Duration, bool) {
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

func (s FollowScope) supersedes(candidate, latest Message) bool {
	if order := candidate.Date.Compare(latest.Date); order != 0 {
		return order > 0
	}
	return s.Live(candidate) && !s.Live(latest)
}

func trackedSends(messages []Message, state FollowState, scope FollowScope) []FollowTrack {
	latest := make(map[string]int)
	for position := range messages {
		if !scope.Own.SentToOthers(messages[position]) {
			continue
		}
		thread := messages[position].Thread
		if current, found := latest[thread]; found && !scope.supersedes(messages[position], messages[current]) {
			continue
		}
		latest[thread] = position
	}
	var tracks []FollowTrack
	for thread, position := range latest {
		sent := messages[position]
		rule, ruled := state.Rules[thread]
		if delay, followed := followDelay(rule, ruled, sent, state, scope.Setting); followed {
			tracks = append(tracks, FollowTrack{Message: sent, Delay: delay, Due: sent.Date.Add(delay)})
		}
	}
	slices.SortFunc(tracks, func(a, b FollowTrack) int {
		return cmp.Or(a.Due.Compare(b.Due), strings.Compare(a.Message.ID, b.Message.ID))
	})
	return tracks
}

// PlanFollowups sorts the tracked sends of a mailbox into open, retired and answered.
func PlanFollowups(messages []Message, state FollowState, scope FollowScope) FollowPlan {
	replies := indexThreads(messages)
	var plan FollowPlan
	tracks := trackedSends(messages, state, scope)
	for position := range tracks {
		track := tracks[position]
		switch {
		case scope.Excluded(track.Message):
		case state.Answered[SendKey(track.Message)] || replies.answers(track, scope.Own):
			plan.Answered = append(plan.Answered, SendKey(track.Message))
		case !scope.Live(track.Message):
			plan.retired = append(plan.retired, track)
		default:
			plan.Open = append(plan.Open, track)
		}
	}
	return plan
}

func (p FollowPlan) due(now time.Time, state FollowState) []FollowTrack {
	var due []FollowTrack
	for position := range p.Open {
		track := p.Open[position]
		if now.Before(track.Due) || !state.checked(track.Due) {
			continue
		}
		due = append(due, track)
	}
	return due
}

// Settle computes what the notices must show after a pass.
func (p FollowPlan) Settle(now time.Time, state FollowState, stored map[string]bool, complete bool) FollowSettlement {
	return FollowSettlement{
		Current:  noticeIDs(slices.Concat(p.Open, p.retired)),
		Due:      p.due(now, state),
		stored:   stored,
		complete: complete,
	}
}

// Unread reports a notice whose send is not in the store while the pass is incomplete.
func (s FollowSettlement) Unread(key string) bool {
	return !s.complete && !s.stored[key]
}

func noticeIDs(tracks []FollowTrack) map[string]string {
	ids := make(map[string]string, len(tracks))
	for position := range tracks {
		ids[SendKey(tracks[position].Message)] = tracks[position].NoticeID()
	}
	return ids
}

// NewFollowState returns the follow-up memory of an empty box.
func NewFollowState() FollowState {
	return FollowState{Rules: make(map[string]FollowRule), Answered: make(map[string]bool)}
}

// Normalize gives the empty maps back to a state read from disk.
func (s *FollowState) Normalize() {
	if s.Rules == nil {
		s.Rules = make(map[string]FollowRule)
	}
	if s.Answered == nil {
		s.Answered = make(map[string]bool)
	}
}

func (s *FollowState) checked(due time.Time) bool {
	return !s.Synced.IsZero() && !s.Synced.Before(due)
}

// Activate starts the follow-ups at the first pass after a setting, and stops them without one.
func (s *FollowState) Activate(setting time.Duration, now time.Time) {
	switch {
	case setting == 0:
		s.Activated = time.Time{}
	case s.Activated.IsZero():
		s.Activated = now
	}
}

// RecordSync records the start of a complete pass.
func (s *FollowState) RecordSync(started time.Time) {
	s.Synced = started
}

// MarkAnswered records the sends that were answered.
func (s *FollowState) MarkAnswered(keys []string) {
	for _, key := range keys {
		s.Answered[key] = true
	}
}

// Prune forgets the answers of sends the store no longer holds.
func (s *FollowState) Prune(stored map[string]bool) {
	maps.DeleteFunc(s.Answered, func(key string, _ bool) bool { return !stored[key] })
}
