package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	friendAddress = "friend@mail.example"
	aliasAddress  = "alias@mail.example"
)

func followClock(start time.Time) *time.Time {
	now := start
	return &now
}

func followContext(clock *time.Time) context.Context {
	return context.WithValue(context.Background(), followClockKey{}, func() time.Time { return *clock })
}

func syncAt(connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail, clock *time.Time) error {
	return connector.Sync(followContext(clock), config, tokenSecrets{token: fake.token})
}

func followMailbox(t *testing.T, fake *fakeGmail) (*contracts.Connector, contracts.ConnectorConfig, *contracts.ConnectorInstance) {
	t.Helper()
	connector, config := mailboxConfigWith(t, fake, "bank.example", osFiles())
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

func sentMail(id, to, thread string, when time.Time) rawMessage {
	raw := gmailMessage(id, fakeAddress, "Relance "+id, "Bonjour", []string{"SENT"}, when)
	raw.ThreadID = thread
	setHeader(&raw, "To", to)
	return raw
}

func replyMail(id, from, thread string, when time.Time, headers ...header) rawMessage {
	raw := gmailMessage(id, from, "Re: relance", "Merci", []string{"INBOX"}, when)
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

func followupEntries(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, clock *time.Time) []followEntry {
	t.Helper()
	output, err := instance.Run(followContext(clock), operationFollowups, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	return decoded[[]followEntry](t, output.Data)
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
	sent := Message{ID: "s", Thread: "t", From: fakeAddress, To: friendAddress, Date: syncWhen()}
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
		track := followTrack{message: sent}
		if got := track.answeredBy([]Message{tc.message}, own); got != tc.answers {
			t.Errorf("%s: answered = %v, want %v", name, got, tc.answers)
		}
	}
}

func TestTheLatestSendOfAThreadIsTheTrackedOne(t *testing.T) {
	base := syncWhen()
	state := followState{Activated: base.Add(-time.Hour), Rules: make(map[string]followRule)}
	messages := []Message{
		{ID: "first", Thread: "t", From: fakeAddress, To: friendAddress, Date: base},
		{ID: "second", Thread: "t", From: fakeAddress, To: friendAddress, Date: base.Add(time.Hour)},
		{ID: "self", Thread: "u", From: fakeAddress, To: fakeAddress, Date: base},
	}
	tracks := trackedSends(messages, ownership{fakeAddress}, state, 3*followDay)
	if len(tracks) != 1 || tracks[0].message.ID != "second" || !tracks[0].due.Equal(base.Add(time.Hour+3*followDay)) {
		t.Fatalf("tracks = %+v, want only the latest send of the thread, due after its delay", tracks)
	}
}

func TestAMessageSentBeforeActivationOrOffOrWithAnOwnRuleIsTracked(t *testing.T) {
	base := syncWhen()
	own := ownership{fakeAddress}
	before := Message{ID: "before", Thread: "a", From: fakeAddress, To: friendAddress, Date: base.Add(-time.Hour)}
	after := Message{ID: "after", Thread: "b", From: fakeAddress, To: friendAddress, Date: base.Add(time.Hour)}
	off := Message{ID: "off", Thread: "c", From: fakeAddress, To: friendAddress, Date: base.Add(time.Hour)}
	ruled := Message{ID: "ruled", Thread: "d", From: fakeAddress, To: friendAddress, Date: base.Add(-time.Hour)}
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
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	*clock = base.Add(time.Hour)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices before the delay = %+v, want none", notices)
	}
	*clock = base.Add(time.Hour + 3*followDay + time.Minute)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 || notices[0].Key != keyNoticeFollowup || notices[0].Params[paramDelay] != "3d" || notices[0].Params[paramTo] != friendAddress {
		t.Fatalf("notices after the delay = %+v, want one follow-up notice", notices)
	}
	*clock = clock.Add(5 * time.Minute)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	again := pendingNotices(t, connector, config)
	if len(again) != 1 || again[0].ID != notices[0].ID {
		t.Fatalf("notices on the next pass = %+v, want the same single notice", again)
	}
	if err := connector.Acknowledge(context.Background(), config, tokenSecrets{token: fake.token}, []string{notices[0].ID}); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(5 * time.Minute)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if reraised := pendingNotices(t, connector, config); len(reraised) != 0 {
		t.Fatalf("notices after the acknowledgement = %+v, want none reposted", reraised)
	}
}

func TestAReplyAfterTheNoticeWithdrawsIt(t *testing.T) {
	base := syncWhen()
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	*clock = base.Add(time.Hour + 4*followDay)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 {
		t.Fatalf("notices = %+v, want the follow-up notice", notices)
	}
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour+3*followDay+time.Minute)))
	*clock = base.Add(time.Hour + 4*followDay + time.Minute)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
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

func TestAFailedSyncRaisesNoNoticeUntilASyncSucceeds(t *testing.T) {
	base := syncWhen()
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	*clock = base.Add(time.Hour)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	*clock = base.Add(time.Hour + 4*followDay)
	if err := connector.Sync(followContext(clock), config, tokenSecrets{token: "wrong"}); err == nil {
		t.Fatal("a sync with a refused token succeeded")
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices after a failed sync = %+v, want none", notices)
	}
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 {
		t.Fatalf("notices after a successful sync = %+v, want one", notices)
	}
}

func TestAMessageSentBeforeTheSettingIsNotFollowedSoOldMessagesCauseNoBurst(t *testing.T) {
	base := syncWhen()
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake)
	fake.add(sentMail("old", friendAddress, "thread-old", base.Add(-10*followDay)))
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	*clock = base.Add(followDay)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices = %+v, want none for a message sent before the setting", notices)
	}
	if entries := followupEntries(t, instance, config, clock); len(entries) != 0 {
		t.Fatalf("follow-ups = %+v, want none", entries)
	}
}

func TestASelfOnlyOrExcludedMessageIsNeitherListedNorNoticed(t *testing.T) {
	base := syncWhen()
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	fake.add(sentMail("self", fakeAddress, "thread-self", base.Add(time.Hour)))
	fake.add(sentMail("bank", "clerk@bank.example", "thread-bank", base.Add(time.Hour)))
	*clock = base.Add(time.Hour + 4*followDay)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if entries := followupEntries(t, instance, config, clock); len(entries) != 0 {
		t.Fatalf("follow-ups = %+v, want none", entries)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Fatalf("notices = %+v, want none", notices)
	}
}

func TestTheFollowupOperationSetsAnOwnDelayAndOffWithdrawsTheNotice(t *testing.T) {
	base := syncWhen()
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	*clock = base.Add(time.Hour + 4*followDay)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 1 {
		t.Fatalf("notices = %+v, want one", notices)
	}
	if _, err := instance.Run(followContext(clock), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: "0d"})); !errors.Is(err, ErrBadFollowupDelay) {
		t.Fatalf("a zero delay error = %v, want ErrBadFollowupDelay", err)
	}
	if _, err := instance.Run(followContext(clock), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "s1", paramDelay: offValue})); err != nil {
		t.Fatal(err)
	}
	withdrawn := pendingNotices(t, connector, config)
	if len(withdrawn) != 1 || !withdrawn[0].Withdraw {
		t.Fatalf("notices after off = %+v, want the notice withdrawn", withdrawn)
	}
	if entries := followupEntries(t, instance, config, clock); len(entries) != 0 {
		t.Fatalf("follow-ups after off = %+v, want none", entries)
	}
}

func TestTheFollowupOperationRefusesAMessageTheBoxDidNotSend(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake)
	clock := followClock(base)
	fake.add(replyMail("r1", friendAddress, "thread-1", base.Add(time.Hour)))
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	_, err := instance.Run(followContext(clock), operationFollowup, editCall(t, config, folderAll, map[string]string{paramID: "r1", paramDelay: "1d"}))
	if !errors.Is(err, ErrNotSentByBox) {
		t.Fatalf("error = %v, want ErrNotSentByBox", err)
	}
}

func TestAnUnreadableFollowupsFileIsReportedAndKept(t *testing.T) {
	fake := newFakeGmail()
	connector, config, _ := followMailbox(t, fake)
	clock := followClock(syncWhen())
	path := filepath.Join(instanceRoot(config), followupsFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := syncAt(connector, config, fake, clock)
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
	clock := followClock(base)
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake)
	if err := syncAt(connector, config, fake, clock); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.put(Message{ID: "bank", Thread: "thread-bank", From: fakeAddress, To: "clerk@bank.example", Date: base.Add(time.Hour), Domains: []string{"bank.example"}}); err != nil {
		t.Fatal(err)
	}
	if entries := followupEntries(t, instance, config, clock); len(entries) != 0 {
		t.Fatalf("follow-ups = %+v, want the excluded message hidden", entries)
	}
}
