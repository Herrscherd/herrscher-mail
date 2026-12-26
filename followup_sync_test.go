package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

var (
	errStoppedPass  = errors.New("the pass stopped")
	errRefusedWrite = errors.New("disk full")
)

type steppedProvider struct {
	provider

	step func(run func() (bool, error)) (bool, error)
}

func (p steppedProvider) pass(ctx context.Context, a *account, lib *library, between func()) (bool, error) {
	return p.step(func() (bool, error) { return p.provider.pass(ctx, a, lib, between) })
}

type agedSend struct {
	fake    *fakeGmail
	account *account
	now     time.Time
	sent    time.Time
}

func newAgedSend(t *testing.T) *agedSend {
	t.Helper()
	aged := &agedSend{fake: newFakeGmail(), now: syncWhen()}
	aged.sent = aged.now.Add(time.Hour)
	aged.account = evictionAccount(t, aged.fake, followClock(&aged.now), maxStoredMessages)
	syncAt(t, aged.account, &aged.now, aged.now)
	aged.fake.add(sentMail("s1", friendAddress, "thread-1", aged.sent))
	syncAt(t, aged.account, &aged.now, aged.sent.Add(2*mailbox.Day))
	aged.now = aged.sent.Add(2*mailbox.Day + time.Hour)
	return aged
}

func (s *agedSend) during(step func(run func() (bool, error)) (bool, error)) {
	s.account.provider = steppedProvider{provider: s.account.provider, step: step}
}

func setAccountDelay(t *testing.T, a *account, delay string) {
	t.Helper()
	if _, err := followupSet(t.Context(), a, editCall(t, contracts.ConnectorConfig{}, mailbox.FolderAll, map[string]string{paramID: "s1", paramDelay: delay})); err != nil {
		t.Fatal(err)
	}
}

func noticeStateOf(t *testing.T, a *account) mailbox.NoticeState {
	t.Helper()
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	state, err := lib.Notices()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func standingNotices(t *testing.T, a *account) []string {
	t.Helper()
	var standing []string
	for _, notice := range noticeStateOf(t, a).Pending {
		if !notice.Withdraw {
			standing = append(standing, notice.ID)
		}
	}
	return standing
}

func refuseWritesOf(a *account, name string) func() {
	rename := a.files.Rename
	a.files.Rename = func(store *os.Root, from, to string) error {
		if filepath.Base(to) == name {
			return errRefusedWrite
		}
		return rename(store, from, to)
	}
	return func() { a.files.Rename = rename }
}

func acknowledgeAll(t *testing.T, a *account) []contracts.OperatorNotice {
	t.Helper()
	config := contracts.ConnectorConfig{Instance: mustName(t), Dir: filepath.Dir(a.root)}
	notices, err := notifyOperator(a.guards)(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	identifiers := make([]string, 0, len(notices))
	for index := range notices {
		identifiers = append(identifiers, notices[index].ID)
	}
	if err := acknowledgeOperator(a.guards)(t.Context(), config, nil, identifiers); err != nil {
		t.Fatal(err)
	}
	return notices
}

func TestABoxThatWasNeverSyncedHasNoNotice(t *testing.T) {
	config := contracts.ConnectorConfig{Instance: mustName(t), Dir: t.TempDir()}
	notices, err := notifyOperator(newGuardTable(0))(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(notices) != 0 {
		t.Fatalf("notices = %+v for a box without a directory, want none", notices)
	}
}

func assertStaleWithoutNotice(t *testing.T, a *account) {
	t.Helper()
	if standing := standingNotices(t, a); len(standing) != 0 {
		t.Fatalf("notices = %v, want none before a complete pass", standing)
	}
	if entries := followupsOf(t, a).Entries; len(entries) != 1 || entries[0].State != mailbox.StateStale {
		t.Fatalf("follow-ups = %+v, want one stale entry", entries)
	}
}

func TestAShorterDelayAfterAPassThatDidNotCompleteRaisesNothing(t *testing.T) {
	cases := map[string]error{"failed": errStoppedPass, "cut by its budget": nil}
	for name, passErr := range cases {
		t.Run(name, func(t *testing.T) {
			aged := newAgedSend(t)
			healthy := aged.account.provider
			aged.during(func(func() (bool, error)) (bool, error) { return false, passErr })
			if err := aged.account.sync(t.Context()); !errors.Is(err, passErr) {
				t.Fatalf("sync = %v, want %v", err, passErr)
			}
			setAccountDelay(t, aged.account, "1d")
			assertStaleWithoutNotice(t, aged.account)
			aged.account.provider = healthy
			aged.fake.add(replyMail("r1", "thread-1", friendAddress, aged.sent.Add(2*mailbox.Day+time.Minute)))
			syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
			if standing := standingNotices(t, aged.account); len(standing) != 0 {
				t.Fatalf("notices = %v once the reply is read, want none", standing)
			}
		})
	}
}

func TestAShorterDelaySetDuringAPassWaitsForItsEnd(t *testing.T) {
	aged := newAgedSend(t)
	entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	aged.during(func(run func() (bool, error)) (bool, error) {
		close(entered)
		<-resume
		return run()
	})
	go func() { done <- aged.account.sync(t.Context()) }()
	<-entered
	setAccountDelay(t, aged.account, "1d")
	early, state := standingNotices(t, aged.account), followStateOf(t, aged.account)
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(early) != 0 || !state.Synced.IsZero() {
		t.Fatalf("notices %v and last sync %v during the pass, want neither", early, state.Synced)
	}
	if standing := standingNotices(t, aged.account); len(standing) != 1 {
		t.Fatalf("notices after the complete pass = %v, want one", standing)
	}
}

func TestARestartAfterAnInterruptedPassHasNoLastSync(t *testing.T) {
	aged := newAgedSend(t)
	aged.during(func(func() (bool, error)) (bool, error) {
		restarted := *aged.account
		restarted.guards = newGuardTable(0)
		setAccountDelay(t, &restarted, "1d")
		assertStaleWithoutNotice(t, &restarted)
		return false, errStoppedPass
	})
	if err := aged.account.sync(t.Context()); !errors.Is(err, errStoppedPass) {
		t.Fatalf("sync = %v, want the interruption", err)
	}
}

func TestAPassDoesNotStartWhenTheLastSyncCannotBeForgotten(t *testing.T) {
	aged := newAgedSend(t)
	refuseWritesOf(aged.account, "followups.json")
	aged.during(func(func() (bool, error)) (bool, error) {
		t.Error("the pass started while the last sync was still recorded")
		return true, nil
	})
	if err := aged.account.sync(t.Context()); !errors.Is(err, errRefusedWrite) {
		t.Fatalf("sync = %v, want the refused write", err)
	}
}

func TestALongerDelayWithdrawsTheNoticeAndRaisesItAgainAtTheNewDueTime(t *testing.T) {
	changes := map[string]func(*testing.T, *account){
		"rule of the thread": func(t *testing.T, a *account) { t.Helper(); setAccountDelay(t, a, "10d") },
		"setting of the box": func(_ *testing.T, a *account) { a.followDelay = 10 * mailbox.Day },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			aged := newAgedSend(t)
			syncAt(t, aged.account, &aged.now, aged.sent.Add(4*mailbox.Day))
			first := standingNotices(t, aged.account)
			change(t, aged.account)
			syncAt(t, aged.account, &aged.now, aged.sent.Add(5*mailbox.Day))
			if standing := standingNotices(t, aged.account); len(first) != 1 || len(standing) != 0 {
				t.Fatalf("notices = %v then %v after the longer delay, want one then none", first, standing)
			}
			syncAt(t, aged.account, &aged.now, aged.sent.Add(11*mailbox.Day))
			if standing := standingNotices(t, aged.account); len(standing) != 1 || standing[0] == first[0] {
				t.Fatalf("notices at the new due time = %v, want one that differs from %v", standing, first)
			}
		})
	}
}

func TestADelayChangedBackBeforeTheAcknowledgementLeavesOneNotice(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := followMailbox(t, fake, followClock(&now))
	syncOK(t, connector, config, fake)
	fake.add(sentMail("s1", friendAddress, "thread-1", base.Add(time.Hour)))
	now = base.Add(time.Hour + 4*mailbox.Day)
	syncOK(t, connector, config, fake)
	first := pendingNotices(t, connector, config)
	setFollowDelay(t, instance, config, "10d")
	if notices := pendingNotices(t, connector, config); len(first) != 1 || len(notices) != 1 || !notices[0].Withdraw || notices[0].ID != first[0].ID {
		t.Fatalf("notices = %+v after 10d, want the withdrawal of %+v", notices, first)
	}
	setFollowDelay(t, instance, config, "3d")
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Withdraw || notices[0].ID != first[0].ID {
		t.Fatalf("notices = %+v back at 3d, want only %+v", notices, first)
	}
}

func TestASendStoredByAPassThatFailedRaisesNothingBeforeItsReplyIsRead(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	a := evictionAccount(t, fake, followClock(&now), maxStoredMessages)
	syncAt(t, a, &now, base)
	sent := base.Add(time.Hour)
	fake.add(sentMail("s1", friendAddress, "thread-1", sent))
	healthy := a.provider
	a.provider = steppedProvider{provider: healthy, step: func(run func() (bool, error)) (bool, error) {
		_, err := run()
		fake.add(replyMail("r1", "thread-1", friendAddress, sent.Add(mailbox.Day)))
		return false, errors.Join(err, errStoppedPass)
	}}
	now = sent.Add(4 * mailbox.Day)
	if err := a.sync(t.Context()); !errors.Is(err, errStoppedPass) {
		t.Fatalf("sync = %v, want the interruption", err)
	}
	assertStaleWithoutNotice(t, a)
	a.provider = healthy
	syncAt(t, a, &now, now.Add(time.Hour))
	if pending := noticeStateOf(t, a).Pending; len(pending) != 0 {
		t.Fatalf("notices = %+v once the reply is read, want none", pending)
	}
}

func TestARefusedWriteOfTheFollowupsRaisesNothing(t *testing.T) {
	aged := newAgedSend(t)
	healthy := aged.account.provider
	var accept func()
	aged.during(func(run func() (bool, error)) (bool, error) {
		accept = refuseWritesOf(aged.account, "followups.json")
		return run()
	})
	aged.now = aged.sent.Add(4 * mailbox.Day)
	if err := aged.account.sync(t.Context()); !errors.Is(err, errRefusedWrite) {
		t.Fatalf("sync = %v, want the refused write", err)
	}
	accept()
	aged.account.provider = healthy
	if state := noticeStateOf(t, aged.account); len(state.Pending) != 0 || len(state.Notified) != 0 {
		t.Fatalf("notices = %+v after the refused write, want none", state)
	}
	aged.fake.add(replyMail("r1", "thread-1", friendAddress, aged.sent.Add(3*mailbox.Day+time.Minute)))
	syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
	if pending := noticeStateOf(t, aged.account).Pending; len(pending) != 0 {
		t.Fatalf("notices = %+v once the reply is read, want none", pending)
	}
}

func TestARefusedWriteOfTheNoticesIsMadeUpByTheNextPass(t *testing.T) {
	aged := newAgedSend(t)
	accept := refuseWritesOf(aged.account, "notices.json")
	aged.now = aged.sent.Add(4 * mailbox.Day)
	if err := aged.account.sync(t.Context()); !errors.Is(err, errRefusedWrite) {
		t.Fatalf("sync = %v, want the refused write", err)
	}
	accept()
	for range 2 {
		syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
		if standing := standingNotices(t, aged.account); len(standing) != 1 {
			t.Fatalf("notices = %v after the next pass, want one", standing)
		}
	}
}

func TestAnAcknowledgedNoticeStaysClearedAndIsWithdrawnAfterARefusedWrite(t *testing.T) {
	aged := newAgedSend(t)
	syncAt(t, aged.account, &aged.now, aged.sent.Add(4*mailbox.Day))
	raised := acknowledgeAll(t, aged.account)
	if len(raised) != 1 || raised[0].Withdraw {
		t.Fatalf("notices = %+v, want the raised notice", raised)
	}
	syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
	if pending := noticeStateOf(t, aged.account).Pending; len(pending) != 0 {
		t.Fatalf("notices = %+v after the acknowledgement, want none", pending)
	}
	aged.fake.add(replyMail("r1", "thread-1", friendAddress, aged.now))
	accept := refuseWritesOf(aged.account, "notices.json")
	aged.now = aged.now.Add(time.Hour)
	if err := aged.account.sync(t.Context()); !errors.Is(err, errRefusedWrite) {
		t.Fatalf("sync = %v, want the refused write", err)
	}
	accept()
	syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
	withdrawn := acknowledgeAll(t, aged.account)
	if len(withdrawn) != 1 || !withdrawn[0].Withdraw || withdrawn[0].ID != raised[0].ID {
		t.Fatalf("notices = %+v after the reply, want the withdrawal of %s", withdrawn, raised[0].ID)
	}
}

func TestAnUnreadableFileOfNoticesIsReportedAndKept(t *testing.T) {
	aged := newAgedSend(t)
	path := filepath.Join(aged.account.root, "notices.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	aged.now = aged.sent.Add(4 * mailbox.Day)
	config := contracts.ConnectorConfig{Instance: mustName(t), Dir: filepath.Dir(aged.account.root)}
	sync := func() error { return aged.account.sync(t.Context()) }
	read := func() error {
		_, err := notifyOperator(aged.account.guards)(t.Context(), config, nil)
		return err
	}
	acknowledge := func() error {
		return acknowledgeOperator(aged.account.guards)(t.Context(), config, nil, []string{"any"})
	}
	for index, use := range []func() error{sync, sync, read, acknowledge} {
		if err := use(); !errors.Is(err, ErrNoticesUnreadable) || errors.Is(err, disk.ErrCorrupt) {
			t.Fatalf("use %d = %v, want only ErrNoticesUnreadable", index, err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != "{not json" {
			t.Fatalf("file = %q and %v, want it kept", raw, err)
		}
	}
}

func TestEveryWriteOfTheNoticesDuringAPassHoldsTheirLock(t *testing.T) {
	aged := newAgedSend(t)
	lib, err := aged.account.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.WriteJSON("notices.json", mailbox.NoticeState{Seen: []string{mailbox.UnreadableNoticeID("gone")}}); err != nil {
		t.Fatal(err)
	}
	guard := aged.account.guards.of(aged.account.root)
	rename := aged.account.files.Rename
	writes := 0
	aged.account.files.Rename = func(store *os.Root, from, to string) error {
		if filepath.Base(to) == "notices.json" {
			writes++
			if guard.noticeMu.TryLock() {
				guard.noticeMu.Unlock()
				t.Errorf("write %d of the notices does not hold their lock", writes)
			}
		}
		return rename(store, from, to)
	}
	syncAt(t, aged.account, &aged.now, aged.sent.Add(4*mailbox.Day))
	if writes != 2 {
		t.Fatalf("writes = %d, want the pruning then the raised notice", writes)
	}
	syncAt(t, aged.account, &aged.now, aged.now.Add(time.Hour))
	if writes != 2 {
		t.Fatalf("writes = %d after a pass that changed nothing, want none more", writes)
	}
}
