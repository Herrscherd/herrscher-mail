package mail

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	followupsFile          = "followups.json"
	settingFollowup        = "followup"
	operationFollowup      = "followup"
	operationFollowups     = "followups"
	paramDelay             = "delay"
	keyNoticeFollowup      = "mail.notice.followup"
	keyFollowupsEmpty      = "mail.followups.empty"
	keyBadFollowupDelay    = "mail.error.bad_followup_delay"
	keyNotSentByBox        = "mail.error.not_sent_by_box"
	keyFollowupsUnreadable = "mail.error.followups_unreadable"
	headerAutoSubmitted    = "Auto-Submitted"
	offValue               = "off"
	followWaiting          = "waiting"
	followUnanswered       = "unanswered"
	followStale            = "stale"
	followAnswered         = "answered"
	followDay              = 24 * time.Hour
	maxFollowupDays        = 365
	maxFollowupDelay       = maxFollowupDays * followDay
)

var (
	// ErrBadFollowupDelay refuses a follow-up delay that is not a positive span of at most a year.
	ErrBadFollowupDelay = &messageError{text: "the follow-up delay is above zero and at most a year, such as 3d or 72h", key: keyBadFollowupDelay}
	// ErrNotSentByBox refuses a follow-up on a message the box did not send to someone else.
	ErrNotSentByBox = &messageError{text: "a follow-up tracks a message the box sent to someone else", key: keyNotSentByBox}
	// ErrFollowupsUnreadable reports a follow-up file that cannot be read, which is never rebuilt.
	ErrFollowupsUnreadable = &messageError{text: "the file of follow-ups cannot be read: it is kept as it is", key: keyFollowupsUnreadable}
	dayDelay               = regexp.MustCompile(`^(\d{1,4})d$`)
)

type followRule struct {
	Off   bool          `json:"off,omitempty"`
	Delay time.Duration `json:"delay,omitempty"`
}

type followState struct {
	Activated  time.Time             `json:"activated"`
	Synced     time.Time             `json:"synced"`
	SyncFailed bool                  `json:"sync_failed"`
	Rules      map[string]followRule `json:"rules"`
	Notified   map[string]string     `json:"notified"`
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
	if message.Date.IsZero() || !o.sentByBox(message) {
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
	return reply.Thread == sent.Thread && reply.Date.After(sent.Date) && !own.sentByBox(reply) && !isBounce(reply) && !isAutoReply(reply)
}

func (t followTrack) answeredBy(messages []Message, own ownership) bool {
	return slices.ContainsFunc(messages, func(reply Message) bool { return isReplyTo(reply, t.message, own) })
}

func (t followTrack) stateAt(now time.Time, answered bool, state followState) string {
	switch {
	case answered:
		return followAnswered
	case now.Before(t.due):
		return followWaiting
	case state.checked(t.due):
		return followUnanswered
	}
	return followStale
}

func (t followTrack) entry(now time.Time, answered bool, state followState) followEntry {
	return followEntry{
		ID: t.message.ID, Thread: t.message.Thread, Recipients: t.message.To, Subject: t.message.Subject,
		Sent: t.message.Date, Delay: delayLabel(t.delay), Due: t.due, State: t.stateAt(now, answered, state),
	}
}

func (s *followState) delayFor(message Message, setting time.Duration) (time.Duration, bool) {
	rule, ruled := s.Rules[message.ID]
	switch {
	case ruled && rule.Off:
		return 0, false
	case ruled && rule.Delay > 0:
		return rule.Delay, true
	case setting > 0 && !s.Activated.IsZero() && !message.Date.Before(s.Activated):
		return setting, true
	}
	return 0, false
}

func (s *followState) checked(due time.Time) bool {
	return !s.SyncFailed && !s.Synced.IsZero() && !s.Synced.Before(due)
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
	if report == nil {
		return
	}
	s.SyncFailed = report.failed
	if !report.failed {
		s.Synced = report.started
	}
}

func (s *followState) prune(messages []Message) {
	known := make(map[string]bool, len(messages))
	for index := range messages {
		known[messages[index].ID] = true
	}
	maps.DeleteFunc(s.Rules, func(id string, _ followRule) bool { return !known[id] })
}

func trackedSends(messages []Message, own ownership, state followState, setting time.Duration) []followTrack {
	latest := make(map[string]Message)
	for index := range messages {
		message := messages[index]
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
		message := latest[thread]
		delay, followed := state.delayFor(message, setting)
		if followed {
			tracks = append(tracks, followTrack{message: message, delay: delay, due: message.Date.Add(delay)})
		}
	}
	slices.SortFunc(tracks, func(a, b followTrack) int {
		return cmp.Or(a.due.Compare(b.due), strings.Compare(a.message.ID, b.message.ID))
	})
	return tracks
}

func followupNotice(track followTrack) noticeEntry {
	return noticeEntry{
		ID:  "followup:" + track.message.ID + ":" + strconv.FormatInt(track.due.Unix(), 10),
		Key: keyNoticeFollowup,
		Params: map[string]any{
			paramTo:      track.message.To,
			paramSubject: track.message.Subject,
			paramDelay:   delayLabel(track.delay),
		},
	}
}

func (l *library) followState() (followState, error) {
	var state followState
	_, err := l.readJSON(followupsFile, &state)
	if errors.Is(err, errCorrupt) {
		return followState{}, errors.Join(ErrFollowupsUnreadable, err)
	}
	if err != nil {
		return followState{}, err
	}
	if state.Rules == nil {
		state.Rules = make(map[string]followRule)
	}
	if state.Notified == nil {
		state.Notified = make(map[string]string)
	}
	return state, nil
}

func (l *library) saveFollowState(state followState) error {
	return l.writeJSON(followupsFile, state)
}

func (l *library) replaceNotice(notice noticeEntry) error {
	state, err := l.noticeState()
	if err != nil {
		return err
	}
	state.Pending = slices.DeleteFunc(state.Pending, func(item noticeEntry) bool { return item.ID == notice.ID })
	state.Pending = append(state.Pending, notice)
	return l.writeJSON(noticesFile, state)
}

func (g *mailboxGuard) replaceNotice(store *library, notice noticeEntry) error {
	g.noticeMu.Lock()
	defer g.noticeMu.Unlock()
	return store.replaceNotice(notice)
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
	own := ownership(selves)
	state.activate(a.followDelay, now)
	state.recordSync(report)
	state.prune(messages)
	live, err := a.raiseFollowups(guard, lib, &state, messages, own, now)
	if err != nil {
		return err
	}
	if err := withdrawFollowups(guard, lib, &state, live); err != nil {
		return err
	}
	return lib.saveFollowState(state)
}

func (a *account) raiseFollowups(guard *mailboxGuard, lib *library, state *followState, messages []Message, own ownership, now time.Time) (map[string]bool, error) {
	live := make(map[string]bool)
	tracks := trackedSends(messages, own, *state, a.followDelay)
	for index := range tracks {
		track := tracks[index]
		if a.exclusions.excludesMessage(track.message) || track.answeredBy(messages, own) {
			continue
		}
		live[track.message.ID] = true
		if _, notified := state.Notified[track.message.ID]; notified || now.Before(track.due) || !state.checked(track.due) {
			continue
		}
		notice := followupNotice(track)
		if err := guard.replaceNotice(lib, notice); err != nil {
			return nil, err
		}
		state.Notified[track.message.ID] = notice.ID
	}
	return live, nil
}

func withdrawFollowups(guard *mailboxGuard, lib *library, state *followState, live map[string]bool) error {
	for identifier, noticeID := range state.Notified {
		if live[identifier] {
			continue
		}
		if err := guard.replaceNotice(lib, noticeEntry{ID: noticeID, Withdraw: true}); err != nil {
			return err
		}
		delete(state.Notified, identifier)
	}
	return nil
}

func followupSet(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	identifier, _ := call.Value(paramID)
	raw, _ := call.Value(paramDelay)
	folder := call.Path(paramFolder).String()
	if !validMessageID(identifier) {
		return contracts.OperationOutput{}, ErrNoMessage
	}
	rule, err := followupRuleOf(raw)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	guard := mailbox.guards.of(mailbox.root)
	err = guard.hold(func() error {
		return mailbox.setFollowRule(ctx, guard, layout, folder, identifier, rule)
	})
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: followChange{ID: identifier, Delay: followRuleLabel(rule)}}, nil
}

func (a *account) setFollowRule(ctx context.Context, guard *mailboxGuard, layout placement, folder, identifier string, rule followRule) error {
	lib, err := a.openLibrary()
	if err != nil {
		return err
	}
	return a.storeFollowRule(ctx, guard, lib, layout, folder, identifier, rule)
}

func (a *account) storeFollowRule(ctx context.Context, guard *mailboxGuard, lib *library, layout placement, folder, identifier string, rule followRule) error {
	if err := a.checkFollowTarget(lib, layout, folder, identifier); err != nil {
		return err
	}
	state, err := lib.followState()
	if err != nil {
		return err
	}
	state.Rules[identifier] = rule
	if err := lib.saveFollowState(state); err != nil {
		return err
	}
	return a.followUpNow(guard, followNow(ctx), nil)
}

func (a *account) checkFollowTarget(lib *library, layout placement, folder, identifier string) error {
	if err := a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
		return err
	}
	return a.checkSentByBox(lib, identifier)
}

func (a *account) checkSentByBox(lib *library, identifier string) error {
	message, err := lib.get(identifier)
	if err != nil {
		return err
	}
	selves, err := a.selfAddresses()
	if err != nil {
		return err
	}
	if !ownership(selves).sentToOthers(message) {
		return ErrNotSentByBox
	}
	return nil
}

func followups(ctx context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	lib, err := mailbox.openLibrary()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	state, err := lib.followState()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	selves, err := mailbox.selfAddresses()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	messages := lib.list()
	own := ownership(selves)
	now := followNow(ctx)
	entries := []followEntry{}
	tracks := trackedSends(messages, own, state, mailbox.followDelay)
	for index := range tracks {
		track := tracks[index]
		if mailbox.exclusions.excludesMessage(track.message) {
			continue
		}
		entries = append(entries, track.entry(now, track.answeredBy(messages, own), state))
	}
	return contracts.OperationOutput{Data: entries}, nil
}

func followupsText(view contracts.TextView) (string, error) {
	var entries []followEntry
	if err := json.Unmarshal(view.Data, &entries); err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return view.Text(keyFollowupsEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(entries))
	for index := range entries {
		entry := entries[index]
		line := entry.ID + "  " + view.Text(followStateKey(entry.State), nil) + "  " + entry.Due.UTC().Format(time.RFC3339)
		if entry.Recipients != "" {
			line += "  " + entry.Recipients
		}
		if entry.Subject != "" {
			line += "  " + entry.Subject
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func followStateKey(state string) string {
	return "mail.followup.state." + state
}

type followClockKey struct{}

func followNow(ctx context.Context) time.Time {
	if clock, ok := ctx.Value(followClockKey{}).(func() time.Time); ok {
		return clock()
	}
	return time.Now()
}

func followupOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationFollowup, Help: "mail.op.followup", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []contracts.OperationParam{
			mailboxParam(), folderParam(),
			{Name: paramID, Help: "mail.param.id", Role: contracts.ParamValue, Required: true},
			{Name: paramDelay, Help: "mail.param.delay", Role: contracts.ParamValue, Required: true},
		},
		MaxDataBytes: messageDataBytes,
	}, followupSet)
}

func followupsOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationFollowups, Help: "mail.op.followups", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []contracts.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, followups).WithText(followupsText)
}
