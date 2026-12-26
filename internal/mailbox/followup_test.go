package mailbox

import (
	"testing"
	"time"
)

const (
	friendAddress = "friend@mail.example"
	aliasAddress  = "alias@mail.example"
	bankAddress   = "clerk@bank.example"
	boxAddress    = "me@example.test"
)

func syncWhen() time.Time {
	return time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
}

func sentFrom(id, thread, to string, when time.Time) Message {
	return Message{ID: id, Thread: thread, From: boxAddress, To: to, Date: when, LabelIDs: []string{SentLabel}}
}

func threeDayScope() FollowScope {
	return FollowScope{
		Own:      Ownership{boxAddress},
		Setting:  3 * Day,
		Excluded: func(Message) bool { return false },
		Live:     func(Message) bool { return true },
	}
}

func TestOnlyALaterMessageFromAnotherAddressOfTheSameThreadAnswers(t *testing.T) {
	sent := sentFrom("s", "t", friendAddress, syncWhen())
	own := Ownership{boxAddress, aliasAddress}
	reply := func(mutate func(*Message)) Message {
		message := Message{ID: "r", Thread: "t", From: friendAddress, Date: syncWhen().Add(time.Hour)}
		mutate(&message)
		return message
	}
	cases := map[string]struct {
		message Message
		answers bool
	}{
		"a later reply":             {reply(func(*Message) {}), true},
		"an earlier message":        {reply(func(m *Message) { m.Date = syncWhen().Add(-time.Hour) }), false},
		"another thread":            {reply(func(m *Message) { m.Thread = "other" }), false},
		"the box itself":            {reply(func(m *Message) { m.From = boxAddress }), false},
		"an alias of the box":       {reply(func(m *Message) { m.From = aliasAddress }), false},
		"a bounce by mailer-daemon": {reply(func(m *Message) { m.From = "Mail Delivery <MAILER-DAEMON@mail.example>" }), false},
		"a multipart report":        {reply(func(m *Message) { m.ContentType = "multipart/report" }), false},
		"an empty sender":           {reply(func(m *Message) { m.From = "" }), false},
		"an automatic answer":       {reply(func(m *Message) { m.AutoSubmitted = "auto-replied" }), false},
		"Auto-Submitted no":         {reply(func(m *Message) { m.AutoSubmitted = "no" }), true},
	}
	for name, tc := range cases {
		if got := indexThreads([]Message{tc.message}).answers(FollowTrack{Message: sent}, own); got != tc.answers {
			t.Errorf("%s: answered = %v, want %v", name, got, tc.answers)
		}
	}
}

func TestADraftIsNeitherTrackedNorAnAnswer(t *testing.T) {
	base := syncWhen()
	own := Ownership{boxAddress}
	state := FollowState{Activated: base.Add(-time.Hour), Rules: make(map[string]FollowRule)}
	sent := sentFrom("s1", "t", friendAddress, base)
	draft := Message{ID: "d", Thread: "t", From: boxAddress, To: friendAddress, Date: base.Add(time.Hour), LabelIDs: []string{DraftLabel}}
	draftReply := Message{ID: "dr", Thread: "t", From: friendAddress, Date: base.Add(time.Hour), LabelIDs: []string{DraftLabel}}
	tracks := trackedSends([]Message{sent, draft}, state, threeDayScope())
	if len(tracks) != 1 || tracks[0].Message.ID != "s1" {
		t.Fatalf("tracks = %+v, want only the real send, not the draft", tracks)
	}
	if indexThreads([]Message{draftReply}).answers(FollowTrack{Message: sent}, own) {
		t.Fatal("a draft from the friend counts as an answer, want no")
	}
	if indexThreads([]Message{draft}).answers(FollowTrack{Message: sent}, own) {
		t.Fatal("a draft of the box counts as an answer, want no")
	}
}

func TestTheLatestSendOfAThreadIsTheTrackedOne(t *testing.T) {
	base := syncWhen()
	state := FollowState{Activated: base.Add(-time.Hour), Rules: make(map[string]FollowRule)}
	messages := []Message{
		sentFrom("first", "t", friendAddress, base),
		sentFrom("second", "t", friendAddress, base.Add(time.Hour)),
		sentFrom("self", "u", boxAddress, base),
	}
	tracks := trackedSends(messages, state, threeDayScope())
	if len(tracks) != 1 || tracks[0].Message.ID != "second" || !tracks[0].Due.Equal(base.Add(time.Hour+3*Day)) {
		t.Fatalf("tracks = %+v, want only the latest send of the thread, due after its delay", tracks)
	}
}

func TestTheRuleOfAThreadCoversItsLaterSends(t *testing.T) {
	base := syncWhen()
	first := sentFrom("s1", "t", friendAddress, base)
	later := sentFrom("s2", "t", friendAddress, base.Add(time.Hour))
	state := func(rules map[string]FollowRule) FollowState {
		return FollowState{Activated: base.Add(-time.Hour), Rules: rules}
	}
	tracks := trackedSends([]Message{first, later}, state(map[string]FollowRule{"t": {Delay: 5 * Day}}), threeDayScope())
	if len(tracks) != 1 || tracks[0].Message.ID != "s2" || tracks[0].Delay != 5*Day {
		t.Fatalf("tracks after a 5d rule on the thread = %+v, want the later send under 5d", tracks)
	}
	if off := trackedSends([]Message{first, later}, state(map[string]FollowRule{"t": {Off: true}}), threeDayScope()); len(off) != 0 {
		t.Fatalf("tracks after an off rule on the thread = %+v, want none", off)
	}
	tracks = trackedSends([]Message{first, later}, state(map[string]FollowRule{"other": {Off: true}}), threeDayScope())
	if len(tracks) != 1 || tracks[0].Message.ID != "s2" || tracks[0].Delay != 3*Day {
		t.Fatalf("tracks after an off rule on another thread = %+v, want the later send under the setting", tracks)
	}
}

func TestAStoredSendToAnExcludedRecipientIsAbsentFromThePlan(t *testing.T) {
	base := syncWhen()
	state := FollowState{Activated: base.Add(-time.Hour), Rules: make(map[string]FollowRule), Answered: make(map[string]bool)}
	messages := []Message{sentFrom("bank", "t", bankAddress, base)}
	scope := threeDayScope()
	scope.Excluded = func(message Message) bool { return message.To == bankAddress }
	plan := PlanFollowups(messages, state, scope)
	if len(plan.Open) != 0 || len(plan.Answered) != 0 {
		t.Fatalf("plan = %+v, want an excluded stored send absent from it", plan)
	}
}

func TestAMessageSentBeforeActivationOrOffOrWithAnOwnRuleIsTracked(t *testing.T) {
	base := syncWhen()
	before := sentFrom("before", "a", friendAddress, base.Add(-time.Hour))
	after := sentFrom("after", "b", friendAddress, base.Add(time.Hour))
	off := sentFrom("off", "c", friendAddress, base.Add(time.Hour))
	ruled := sentFrom("ruled", "d", friendAddress, base.Add(-time.Hour))
	state := FollowState{
		Activated: base,
		Rules:     map[string]FollowRule{"c": {Off: true}, "d": {Delay: time.Hour}},
	}
	tracked := make(map[string]bool)
	for _, track := range trackedSends([]Message{before, after, off, ruled}, state, threeDayScope()) {
		tracked[track.Message.ID] = true
	}
	if tracked["before"] || tracked["off"] || !tracked["after"] || !tracked["ruled"] {
		t.Fatalf("tracked = %v, want after and ruled only", tracked)
	}
}
