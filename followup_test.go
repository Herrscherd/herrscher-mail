package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	friendAddress = "friend@mail.example"
	aliasAddress  = "alias@mail.example"
	bankAddress   = "clerk@bank.example"
)

func followClock(now *time.Time) func() time.Time {
	return func() time.Time { return *now }
}

func followMailbox(t *testing.T, fake *fakeGmail, clock func() time.Time) (*contracts.Connector, contracts.ConnectorConfig, *contracts.ConnectorInstance) {
	t.Helper()
	connector, config := mailboxConfigWith(t, fake, "bank.example", osFiles(), clock)
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example", settingFollowup: "3d"}}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return connector, config, instance
}

func syncWith(connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail) error {
	return connector.Sync(context.Background(), config, tokenSecrets{token: fake.token})
}

func syncOK(t *testing.T, connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail) {
	t.Helper()
	if err := syncWith(connector, config, fake); err != nil {
		t.Fatal(err)
	}
}

func sentMail(id, to, thread string, when time.Time) rawMessage {
	raw := gmailMessage(id, fakeAddress, "Relance "+id, "Bonjour", []string{gmailSent}, when)
	raw.ThreadID = thread
	setHeader(&raw, "To", to)
	return raw
}

func draftMail(id, thread string, when time.Time) rawMessage {
	raw := gmailMessage(id, fakeAddress, "Brouillon "+id, "Bonjour", []string{gmailDraft}, when)
	raw.ThreadID = thread
	return raw
}

func replyMail(id, from, thread string, when time.Time, headers ...header) rawMessage {
	raw := gmailMessage(id, from, "Re: relance", "Merci", []string{gmailInbox}, when)
	raw.ThreadID = thread
	raw.Payload.Headers = append(raw.Payload.Headers, headers...)
	return raw
}

func setHeader(raw *rawMessage, name, value string) {
	for index := range raw.Payload.Headers {
		if raw.Payload.Headers[index].Name == name {
			raw.Payload.Headers[index].Value = value
		}
	}
}

func sentFrom(id, thread, to string, when time.Time) Message {
	return Message{ID: id, Thread: thread, From: fakeAddress, To: to, Date: when, LabelIDs: []string{gmailSent}}
}

func followupListing(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig) followupsListing {
	t.Helper()
	output, err := instance.Run(context.Background(), operationFollowups, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	return decoded[followupsListing](t, output.Data)
}

func evictionAccount(t *testing.T, fake *fakeGmail, clock func() time.Time, capacity int) *account {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	config := contracts.ConnectorConfig{
		Instance: mustName(t), Kind: kindGmail, Dir: t.TempDir(),
		Settings: contracts.PluginConfig{Settings: map[string]string{settingFollowup: "3d"}},
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := newAccount(config, server.URL+"/users/me", server.Client(), time.Millisecond, tokenSecrets{token: fake.token}, newGuardTable(0), osFiles(), clock)
	if err != nil {
		t.Fatal(err)
	}
	a.capacity = capacity
	return a
}

func TestTheDelayOfAFollowUpIsDaysOrHoursWithinAYear(t *testing.T) {
	valid := map[string]time.Duration{"3d": 3 * followDay, "72h": 72 * time.Hour, "365d": maxFollowupDelay, "90m": 90 * time.Minute}
	for raw, want := range valid {
		got, err := parseFollowupDelay(raw)
		if err != nil || got != want {
			t.Errorf("parseFollowupDelay(%q) = %v, %v, want %v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "0d", "0h", "-1h", "366d", "9999d", "soon", "3 jours"} {
		if _, err := parseFollowupDelay(raw); !errors.Is(err, ErrBadFollowupDelay) {
			t.Errorf("parseFollowupDelay(%q) error = %v, want ErrBadFollowupDelay", raw, err)
		}
	}
	if delay, err := followupSetting(""); err != nil || delay != 0 {
		t.Errorf("an empty setting = %v, %v, want no follow-up", delay, err)
	}
}

func TestOnlyALaterMessageFromAnotherAddressOfTheSameThreadAnswers(t *testing.T) {
	sent := sentFrom("s", "t", friendAddress, syncWhen())
	own := ownership{fakeAddress, aliasAddress}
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
		"the box itself":            {reply(func(m *Message) { m.From = fakeAddress }), false},
		"an alias of the box":       {reply(func(m *Message) { m.From = aliasAddress }), false},
		"a bounce by mailer-daemon": {reply(func(m *Message) { m.From = "Mail Delivery <MAILER-DAEMON@mail.example>" }), false},
		"a multipart report":        {reply(func(m *Message) { m.ContentType = "multipart/report" }), false},
		"an empty sender":           {reply(func(m *Message) { m.From = "" }), false},
		"an automatic answer":       {reply(func(m *Message) { m.AutoSubmitted = "auto-replied" }), false},
		"Auto-Submitted no":         {reply(func(m *Message) { m.AutoSubmitted = "no" }), true},
	}
	for name, tc := range cases {
		if got := indexThreads([]Message{tc.message}).answers(followTrack{message: sent}, own); got != tc.answers {
			t.Errorf("%s: answered = %v, want %v", name, got, tc.answers)
		}
	}
}

func TestADraftIsNeitherTrackedNorAnAnswer(t *testing.T) {
	base := syncWhen()
	own := ownership{fakeAddress}
	state := followState{Activated: base.Add(-time.Hour), Rules: make(map[string]followRule)}
	sent := sentFrom("s1", "t", friendAddress, base)
	draft := Message{ID: "d", Thread: "t", From: fakeAddress, To: friendAddress, Date: base.Add(time.Hour), LabelIDs: []string{gmailDraft}}
	draftReply := Message{ID: "dr", Thread: "t", From: friendAddress, Date: base.Add(time.Hour), LabelIDs: []string{gmailDraft}}
	tracks := trackedSends([]Message{sent, draft}, own, state, 3*followDay)
	if len(tracks) != 1 || tracks[0].message.ID != "s1" {
		t.Fatalf("tracks = %+v, want only the real send, not the draft", tracks)
	}
	if indexThreads([]Message{draftReply}).answers(followTrack{message: sent}, own) {
		t.Fatal("a draft from the friend counts as an answer, want no")
	}
	if indexThreads([]Message{draft}).answers(followTrack{message: sent}, own) {
		t.Fatal("a draft of the box counts as an answer, want no")
	}
}

func TestTheLatestSendOfAThreadIsTheTrackedOne(t *testing.T) {
	base := syncWhen()
	state := followState{Activated: base.Add(-time.Hour), Rules: make(map[string]followRule)}
	messages := []Message{
		sentFrom("first", "t", friendAddress, base),
		sentFrom("second", "t", friendAddress, base.Add(time.Hour)),
		sentFrom("self", "u", fakeAddress, base),
	}
	tracks := trackedSends(messages, ownership{fakeAddress}, state, 3*followDay)
	if len(tracks) != 1 || tracks[0].message.ID != "second" || !tracks[0].due.Equal(base.Add(time.Hour+3*followDay)) {
		t.Fatalf("tracks = %+v, want only the latest send of the thread, due after its delay", tracks)
	}
}

func TestTheLastRuleOfAThreadCoversItsLaterSends(t *testing.T) {
	base := syncWhen()
	own := ownership{fakeAddress}
	first := sentFrom("s1", "t", friendAddress, base)
	later := sentFrom("s2", "t", friendAddress, base.Add(time.Hour))
	state := func(rules map[string]followRule) followState {
		return followState{Activated: base.Add(-time.Hour), Rules: rules}
	}
	tracks := trackedSends([]Message{first, later}, own, state(map[string]followRule{"s1": {Delay: 5 * followDay}}), 3*followDay)
	if len(tracks) != 1 || tracks[0].message.ID != "s2" || tracks[0].delay != 5*followDay {
		t.Fatalf("tracks after a 5d rule on the first send = %+v, want the later send under 5d", tracks)
	}
	if tracks := trackedSends([]Message{first, later}, own, state(map[string]followRule{"s1": {Off: true}}), 3*followDay); len(tracks) != 0 {
		t.Fatalf("tracks after an off rule on the first send = %+v, want none", tracks)
	}
}

func TestAMessageSentBeforeActivationOrOffOrWithAnOwnRuleIsTracked(t *testing.T) {
	base := syncWhen()
	own := ownership{fakeAddress}
	before := sentFrom("before", "a", friendAddress, base.Add(-time.Hour))
	after := sentFrom("after", "b", friendAddress, base.Add(time.Hour))
	off := sentFrom("off", "c", friendAddress, base.Add(time.Hour))
	ruled := sentFrom("ruled", "d", friendAddress, base.Add(-time.Hour))
	state := followState{
		Activated: base,
		Rules:     map[string]followRule{"off": {Off: true}, "ruled": {Delay: time.Hour}},
	}
	tracked := make(map[string]bool)
	for _, track := range trackedSends([]Message{before, after, off, ruled}, own, state, 3*followDay) {
		tracked[track.message.ID] = true
	}
	if tracked["before"] || tracked["off"] || !tracked["after"] || !tracked["ruled"] {
		t.Fatalf("tracked = %v, want after and ruled only", tracked)
	}
}

func TestAFollowedMessageRaisesOneNoticeWhenItsDelayPassesWithoutReply(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour)
	syncOK(t, connector, config, fake)
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices before the delay = %+v, want none", notices)
	}
	now = base.Add(time.Hour + 3*followDay + time.Minute)
	syncOK(t, connector, config, fake)
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 || notices[0].Key != keyNoticeFollowup || notices[0].Params[paramDelay] != "3d" || notices[0].Params[paramTo] != friendAddress {
		t.Fatalf("notices after the delay = %+v, want one follow-up notice", notices)
	}
	now = now.Add(5 * time.Minute)
	syncOK(t, connector, config, fake)
	again := pendingNotices(t, connector, config)
	if len(again) != 1 || again[0].ID != notices[0].ID {
		t.Fatalf("notices on the next pass = %+v, want the same single notice", again)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notices[0].ID}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	syncOK(t, connector, config, fake)
	if reraised := pendingNotices(t, connector, config); len(reraised) != 0 {
		t.Fatalf("notices after the acknowledgement = %+v, want none reposted", reraised)
	}
}

func TestAReplyAfterTheNoticeWithdrawsIt(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 {
		t.Fatalf("notices = %+v, want the follow-up notice", notices)
	}
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour+3*followDay+time.Minute)))
	now = base.Add(time.Hour + 4*followDay + time.Minute)
	syncOK(t, connector, config, fake)
	withdrawn := pendingNotices(t, connector, config)
	if len(withdrawn) != 1 || !withdrawn[0].Withdraw || withdrawn[0].ID != notices[0].ID {
		t.Fatalf("notices after the reply = %+v, want the same notice withdrawn", withdrawn)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notices[0].ID}); err != nil {
		t.Fatal(err)
	}
	if left := pendingNotices(t, connector, config); len(left) != 0 {
		t.Fatalf("notices after the acknowledgement = %+v, want none", left)
	}
}

func TestAnAcknowledgeClearsOnlyWhatNotifyGave(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 || notices[0].Withdraw {
		t.Fatalf("notices = %+v, want the raised notice", notices)
	}
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour+4*followDay+time.Minute)))
	now = now.Add(time.Minute)
	syncOK(t, connector, config, fake)
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notices[0].ID}); err != nil {
		t.Fatal(err)
	}
	pending := pendingNotices(t, connector, config)
	if len(pending) != 1 || !pending[0].Withdraw || pending[0].ID != notices[0].ID {
		t.Fatalf("notices after acknowledging the notice = %+v, want the withdrawal still returned", pending)
	}
}

func TestAReraisedNoticeIsNotClearedByAckOfItsWithdrawal(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 {
		t.Fatalf("notices = %+v, want the raised notice", notices)
	}
	if _, err := instance.Run(context.Background(), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: offValue})); err != nil {
		t.Fatal(err)
	}
	if withdrawn := pendingNotices(t, connector, config); len(withdrawn) != 1 || !withdrawn[0].Withdraw {
		t.Fatalf("notices after off = %+v, want the withdrawal", withdrawn)
	}
	if _, err := instance.Run(context.Background(), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: "3d"})); err != nil {
		t.Fatal(err)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notices[0].ID}); err != nil {
		t.Fatal(err)
	}
	again := pendingNotices(t, connector, config)
	if len(again) != 1 || again[0].Withdraw || again[0].ID != notices[0].ID {
		t.Fatalf("notices after the re-raise and the acknowledgement = %+v, want the re-raised notice returned", again)
	}
}

func TestAFailedSyncRaisesNoNoticeUntilASyncSucceeds(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour)
	syncOK(t, connector, config, fake)
	now = base.Add(time.Hour + 4*followDay)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: "wrong"}); err == nil {
		t.Fatal("a sync with a refused token succeeded")
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices after a failed sync = %+v, want none", notices)
	}
	syncOK(t, connector, config, fake)
	if notices := pendingNotices(t, connector, config); len(notices) != 1 {
		t.Fatalf("notices after a successful sync = %+v, want one", notices)
	}
}

func TestAMessageSentBeforeTheSettingIsNotFollowedSoOldMessagesCauseNoBurst(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	fake.add(sentMail("old", friendAddress, "thread-old", base.Add(-10*followDay)))
	syncOK(t, connector, config, fake)
	now = base.Add(followDay)
	syncOK(t, connector, config, fake)
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices = %+v, want none for a message sent before the setting", notices)
	}
	if listing := followupListing(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("follow-ups = %+v, want none", listing.Entries)
	}
}

func TestASelfOnlyOrExcludedMessageIsNeitherListedNorNoticed(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("self", fakeAddress, "thread-self", base.Add(time.Hour)))
	fake.add(sentMail("bank", bankAddress, "thread-bank", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	if listing := followupListing(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("follow-ups = %+v, want none", listing.Entries)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices = %+v, want none", notices)
	}
}

func TestAnExclusionAddedAfterANoticeWithdrawsItOnTheNextFollowUp(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config := mailboxConfigWith(t, fake, "", osFiles(), followClock(&now))
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingFollowup: "3d"}}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	syncOK(t, connector, config, fake)
	fake.add(sentMail("b1", bankAddress, "thread-bank", base.Add(time.Hour)))
	fake.add(sentMail("m2", friendAddress, "thread-friend", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	notices := pendingNotices(t, connector, config)
	bankNotice, found := noticeFor(notices, bankAddress)
	if len(notices) != 2 || !found {
		t.Fatalf("notices = %+v, want the notices for the bank send and the friend send", notices)
	}
	excluding := contracts.ConnectorConfig{
		Instance: config.Instance, Kind: config.Kind, Dir: config.Dir,
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example", settingFollowup: "3d"}},
	}
	excludingInstance, err := connector.Build(context.Background(), excluding, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := excludingInstance.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := excludingInstance.Run(context.Background(), operationFollowup, editCall(t, excluding, folderAll, map[string]string{paramID: "m2", paramDelay: "5d"})); err != nil {
		t.Fatal(err)
	}
	after := pendingNotices(t, connector, excluding)
	if _, ok := withdrawalOf(after, bankNotice.ID); !ok {
		t.Fatalf("notices after the exclusion = %+v, want the bank notice withdrawn", after)
	}
	if friendNotice, found := noticeFor(after, friendAddress); !found || friendNotice.Withdraw {
		t.Fatalf("notices after the exclusion = %+v, want the friend notice still raised", after)
	}
}

func noticeFor(notices []contracts.OperatorNotice, recipient string) (contracts.OperatorNotice, bool) {
	for index := range notices {
		if !notices[index].Withdraw && notices[index].Params[paramTo] == recipient {
			return notices[index], true
		}
	}
	return contracts.OperatorNotice{}, false
}

func withdrawalOf(notices []contracts.OperatorNotice, id string) (contracts.OperatorNotice, bool) {
	for index := range notices {
		if notices[index].Withdraw && notices[index].ID == id {
			return notices[index], true
		}
	}
	return contracts.OperatorNotice{}, false
}

func TestFollowupsListsOnlyOpenFollowUpsWithinItsBound(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	total := ListMessages + 5
	for index := range total {
		id := fmt.Sprintf("s%03d", index)
		fake.add(sentMail(id, friendAddress, "thread-"+id, base.Add(time.Duration(index)*time.Minute)))
	}
	now = base.Add(followDay)
	for range 10 {
		syncOK(t, connector, config, fake)
	}
	listing := followupListing(t, instance, config)
	if listing.Total != total || !listing.Truncated || len(listing.Entries) != ListMessages {
		t.Fatalf("listing = %d entries, total %d, truncated %v, want %d, total %d, truncated", len(listing.Entries), listing.Total, listing.Truncated, ListMessages, total)
	}
	if listing.Entries[0].ID != "s000" {
		t.Fatalf("first entry = %s, want the nearest due", listing.Entries[0].ID)
	}
	fake.add(replyMail("r0", friendAddress, "thread-s000", base.Add(followDay+time.Minute)))
	now = base.Add(followDay + 2*time.Minute)
	syncOK(t, connector, config, fake)
	after := followupListing(t, instance, config)
	if after.Total != total-1 || after.Entries[0].ID != "s001" {
		t.Fatalf("after the reply: total %d, first %s, want total %d and s001 first", after.Total, after.Entries[0].ID, total-1)
	}
}

func TestAnUnansweredSendIsNotEvicted(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	fake.add(sentMail("s1", friendAddress, "thread-1", base))
	fake.add(gmailMessage("z", "other@mail.example", "Autre", "Bonjour", []string{gmailInbox}, base.Add(time.Hour)))
	a := evictionAccount(t, fake, followClock(&now), 1)
	if err := a.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if !hasMessage(lib.list(), "s1") {
		t.Fatal("the unanswered send was evicted, want it kept while it is followed")
	}
}

func TestAnEvictedReplyDoesNotRaiseANoticeForItsAnsweredSend(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	starred := sentMail("s1", friendAddress, "thread-1", base)
	starred.LabelIDs = append(starred.LabelIDs, "STARRED")
	fake.add(starred)
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour)))
	a := evictionAccount(t, fake, followClock(&now), 1)
	if err := a.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	now = base.Add(4 * followDay)
	if err := a.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if hasMessage(lib.list(), "r1") {
		t.Fatal("the reply was not evicted, the scenario does not hold")
	}
	state, err := lib.followState()
	if err != nil {
		t.Fatal(err)
	}
	if _, notified := state.Notified["s1"]; notified || !state.Answered["s1"] {
		t.Fatalf("state = %+v, want the send answered and no notice after the reply was evicted", state)
	}
}

func TestAnUnreadableFollowupsFileEvictsNothing(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	fake.add(gmailMessage("a", "other@mail.example", "Un", "Bonjour", []string{gmailInbox}, base))
	fake.add(gmailMessage("b", "other@mail.example", "Deux", "Bonjour", []string{gmailInbox}, base.Add(time.Hour)))
	a := evictionAccount(t, fake, followClock(&now), 1)
	if err := os.WriteFile(filepath.Join(a.root, followupsFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.sync(t.Context()); !errors.Is(err, ErrFollowupsUnreadable) {
		t.Fatalf("sync error = %v, want ErrFollowupsUnreadable", err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(lib.list()); got != 2 {
		t.Fatalf("stored messages = %d, want 2 kept while the follow-up file is unreadable", got)
	}
}

func hasMessage(messages []Message, id string) bool {
	for index := range messages {
		if messages[index].ID == id {
			return true
		}
	}
	return false
}

func TestTheFollowupOperationSetsAnOwnDelayAndOffWithdrawsTheNotice(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	if notices := pendingNotices(t, connector, config); len(notices) != 1 {
		t.Fatalf("notices = %+v, want one", notices)
	}
	if _, err := instance.Run(context.Background(), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: "0d"})); !errors.Is(err, ErrBadFollowupDelay) {
		t.Fatalf("a zero delay error = %v, want ErrBadFollowupDelay", err)
	}
	if _, err := instance.Run(context.Background(), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: offValue})); err != nil {
		t.Fatal(err)
	}
	withdrawn := pendingNotices(t, connector, config)
	if len(withdrawn) != 1 || !withdrawn[0].Withdraw {
		t.Fatalf("notices after off = %+v, want the notice withdrawn", withdrawn)
	}
	if listing := followupListing(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("follow-ups after off = %+v, want none", listing.Entries)
	}
}

func TestTheFollowupOperationRefusesAMessageTheBoxDidNotSend(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour)))
	syncOK(t, connector, config, fake)
	_, err := instance.Run(context.Background(), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "r1", paramDelay: "1d"}))
	if !errors.Is(err, ErrNotSentByBox) {
		t.Fatalf("error = %v, want ErrNotSentByBox", err)
	}
}

func TestAnUnreadableFollowupsFileIsReportedAndKept(t *testing.T) {
	now := syncWhen()
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake, followClock(&now))
	path := filepath.Join(instanceRoot(config), followupsFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := syncWith(connector, config, fake)
	if !errors.Is(err, ErrFollowupsUnreadable) {
		t.Fatalf("sync error = %v, want ErrFollowupsUnreadable", err)
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil || string(raw) != "{not json" {
		t.Fatalf("the unreadable file = %q, %v, want it kept as it was", raw, readErr)
	}
}

func TestAnExcludedMessageAlreadyStoredIsHiddenFromTheListing(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.put(Message{ID: "bank", Thread: "thread-bank", From: fakeAddress, To: bankAddress, Date: base.Add(time.Hour), Domains: []string{"bank.example"}, LabelIDs: []string{gmailSent}}); err != nil {
		t.Fatal(err)
	}
	now = base.Add(4 * followDay)
	if listing := followupListing(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("follow-ups = %+v, want the excluded message hidden", listing.Entries)
	}
}
