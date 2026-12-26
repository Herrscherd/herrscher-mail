package mail

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

var errStoppedPass = errors.New("the pass stopped")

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
	syncAt(t, aged.account, &aged.now, aged.sent.Add(2*followDay))
	aged.now = aged.sent.Add(2*followDay + time.Hour)
	return aged
}

func (s *agedSend) during(step func(run func() (bool, error)) (bool, error)) {
	s.account.provider = steppedProvider{provider: s.account.provider, step: step}
}

func setAccountDelay(t *testing.T, a *account, delay string) {
	t.Helper()
	if _, err := followupSet(t.Context(), a, editCall(t, contracts.ConnectorConfig{}, folderAll, map[string]string{paramID: "s1", paramDelay: delay})); err != nil {
		t.Fatal(err)
	}
}

func standingNotices(t *testing.T, a *account) []string {
	t.Helper()
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	state, err := lib.noticeState()
	if err != nil {
		t.Fatal(err)
	}
	var standing []string
	for _, notice := range state.Pending {
		if !notice.Withdraw {
			standing = append(standing, notice.ID)
		}
	}
	return standing
}

func assertStaleWithoutNotice(t *testing.T, a *account) {
	t.Helper()
	if standing := standingNotices(t, a); len(standing) != 0 {
		t.Fatalf("notices = %v, want none before a complete pass", standing)
	}
	if entries := followupsOf(t, a).Entries; len(entries) != 1 || entries[0].State != followStale {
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
			aged.fake.add(replyMail("r1", "thread-1", friendAddress, aged.sent.Add(2*followDay+time.Minute)))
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
	errRefused := errors.New("disk full")
	rename := aged.account.files.rename
	aged.account.files.rename = func(from, to string) error {
		if filepath.Base(to) == followupsFile {
			return errRefused
		}
		return rename(from, to)
	}
	aged.during(func(func() (bool, error)) (bool, error) {
		t.Error("the pass started while the last sync was still recorded")
		return true, nil
	})
	if err := aged.account.sync(t.Context()); !errors.Is(err, errRefused) {
		t.Fatalf("sync = %v, want the refused write", err)
	}
}

func TestALongerDelayWithdrawsTheNoticeAndRaisesItAgainAtTheNewDueTime(t *testing.T) {
	changes := map[string]func(*testing.T, *account){
		"rule of the thread": func(t *testing.T, a *account) { t.Helper(); setAccountDelay(t, a, "10d") },
		"setting of the box": func(_ *testing.T, a *account) { a.followDelay = 10 * followDay },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			aged := newAgedSend(t)
			syncAt(t, aged.account, &aged.now, aged.sent.Add(4*followDay))
			first := standingNotices(t, aged.account)
			change(t, aged.account)
			syncAt(t, aged.account, &aged.now, aged.sent.Add(5*followDay))
			if standing := standingNotices(t, aged.account); len(first) != 1 || len(standing) != 0 {
				t.Fatalf("notices = %v then %v after the longer delay, want one then none", first, standing)
			}
			syncAt(t, aged.account, &aged.now, aged.sent.Add(11*followDay))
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
	now = base.Add(time.Hour + 4*followDay)
	syncOK(t, connector, config, fake)
	first := pendingNotices(t, connector, config)
	setFollowDelay(t, instance, config, "s1", "10d")
	if notices := pendingNotices(t, connector, config); len(first) != 1 || len(notices) != 1 || !notices[0].Withdraw || notices[0].ID != first[0].ID {
		t.Fatalf("notices = %+v after 10d, want the withdrawal of %+v", notices, first)
	}
	setFollowDelay(t, instance, config, "s1", "3d")
	if notices := pendingNotices(t, connector, config); len(notices) != 1 || notices[0].Withdraw || notices[0].ID != first[0].ID {
		t.Fatalf("notices = %+v back at 3d, want only %+v", notices, first)
	}
}
