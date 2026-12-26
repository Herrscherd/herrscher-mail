package mail

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const imapSentUID = 1

type renumbering struct {
	name       string
	unfinished int
	evicted    bool
}

func renumberings() []renumbering {
	return []renumbering{
		{name: "read again at once"},
		{name: "read again after an unfinished pass", unfinished: 1},
		{name: "read again after the old copy was evicted", unfinished: 2, evicted: true},
	}
}

func (b *imapFollowBox) renumberSent(t *testing.T, how renumbering, check func(step string)) {
	t.Helper()
	b.fake.setValidity(b.sent, 2)
	b.fake.dropBody(imapSentUID)
	if how.evicted {
		b.account.capacity = 0
	}
	for range how.unfinished {
		syncIMAP(t, b.account)
		check("unfinished pass")
	}
	if stored := len(b.questions(t)); how.evicted && stored != 0 {
		t.Fatalf("stored copies of the send = %d, want it evicted for the scenario to hold", stored)
	}
	b.account.capacity = maxStoredMessages
	b.fake.restoreBodies()
	for range 2 {
		syncIMAP(t, b.account)
		check("whole pass")
	}
	if copies := b.questions(t); len(copies) != 1 {
		t.Fatalf("stored copies of the send = %+v, want the one read again", copies)
	}
}

func (b *imapFollowBox) questions(t *testing.T) []mailbox.Message {
	t.Helper()
	lib, err := b.account.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(lib.List(), func(message mailbox.Message) bool { return message.MessageID != imapSentRoot })
}

func (b *imapFollowBox) leaveOnlyARetiredCopy(t *testing.T) {
	t.Helper()
	for _, identifier := range []string{"<note1@example.test>", "<note2@example.test>"} {
		b.fake.add(b.sent, threadedRaw(fakeIMAPUser, fakeIMAPUser, identifier, "", imapPlainType, b.sentAt.Add(time.Hour)), imapFlagSeen)
	}
	b.fake.setValidity(b.sent, 2)
	setExaminable(t, b.account, 1)
	syncIMAP(t, b.account)
	if copies := b.questions(t); len(copies) != 1 {
		t.Fatalf("stored copies of the send = %+v, want the retired one", copies)
	}
}

func (b *imapFollowBox) passDelay() {
	b.now = b.sentAt.Add(3*mailbox.Day + time.Minute)
}

func TestIMAPAcknowledgedNoticeIsNotRaisedAgainWhenTheFolderIsRenumbered(t *testing.T) {
	for _, how := range renumberings() {
		t.Run(how.name, func(t *testing.T) {
			box := newIMAPFollowBox(t, "")
			box.passDelay()
			syncIMAP(t, box.account)
			if notices := acknowledgeAll(t, box.account); len(notices) != 1 {
				t.Fatalf("notices = %+v, want one to acknowledge", notices)
			}
			box.renumberSent(t, how, func(step string) {
				if pending := noticeStateOf(t, box.account).Pending; len(pending) != 0 {
					t.Fatalf("notices after the %s = %+v, want none: the send was already notified", step, pending)
				}
			})
			if entries := followupsOf(t, box.account).Entries; len(entries) != 1 || entries[0].ID != box.questions(t)[0].ID {
				t.Fatalf("follow-ups = %+v, want the copy read again", entries)
			}
		})
	}
}

func TestIMAPAnsweredSendStaysAnsweredWhenItsFolderIsRenumbered(t *testing.T) {
	for _, how := range renumberings() {
		t.Run(how.name, func(t *testing.T) {
			box := newIMAPFollowBox(t, "")
			reply := box.fake.add(box.inbox, box.replyRaw(friendAddress, "", imapPlainType))
			syncIMAP(t, box.account)
			box.fake.remove(box.inbox, reply)
			box.passDelay()
			syncIMAP(t, box.account)
			box.renumberSent(t, how, func(step string) {
				if standing := standingNotices(t, box.account); len(standing) != 0 {
					t.Fatalf("notices after the %s = %v, want none: the send was answered", step, standing)
				}
			})
		})
	}
}

func TestIMAPRetiredCopyNeitherRaisesNorWithdrawsANotice(t *testing.T) {
	for name, raisedBefore := range map[string]bool{"notice raised before": true, "no notice before": false} {
		t.Run(name, func(t *testing.T) {
			box := newIMAPFollowBox(t, "")
			if raisedBefore {
				box.passDelay()
				syncIMAP(t, box.account)
			}
			before := standingNotices(t, box.account)
			if raisedBefore != (len(before) == 1) {
				t.Fatalf("notices = %v before the folder is renumbered, want one: %t", before, raisedBefore)
			}
			box.leaveOnlyARetiredCopy(t)
			box.passDelay()
			syncIMAP(t, box.account)
			if standing := standingNotices(t, box.account); !slices.Equal(standing, before) {
				t.Fatalf("notices = %v after a complete pass, want %v unchanged", standing, before)
			}
			if entries := followupsOf(t, box.account).Entries; len(entries) != 0 {
				t.Fatalf("follow-ups = %+v, want none", entries)
			}
			assertEvictionWithdrawsTheNotice(t, box)
		})
	}
}

func assertEvictionWithdrawsTheNotice(t *testing.T, box *imapFollowBox) {
	t.Helper()
	box.account.capacity = 1
	syncIMAP(t, box.account)
	if copies := box.questions(t); len(copies) != 0 {
		t.Fatalf("stored copies of the send = %+v, want the retired one evicted", copies)
	}
	syncIMAP(t, box.account)
	if standing := standingNotices(t, box.account); len(standing) != 0 {
		t.Fatalf("notices = %v, want none once the send is no longer stored", standing)
	}
}

func TestIMAPReplyWithdrawsTheNoticeOfASendKnownOnlyByItsRetiredCopy(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	box.passDelay()
	syncIMAP(t, box.account)
	box.leaveOnlyARetiredCopy(t)
	if standing := standingNotices(t, box.account); len(standing) != 1 {
		t.Fatalf("notices = %v before the reply, want one", standing)
	}
	box.fake.add(box.inbox, box.replyRaw(friendAddress, "", imapPlainType))
	syncIMAP(t, box.account)
	if copies := box.questions(t); len(copies) != 1 {
		t.Fatalf("stored copies of the send = %+v, want the retired one", copies)
	}
	if standing := standingNotices(t, box.account); len(standing) != 0 {
		t.Fatalf("notices = %v after the reply, want none", standing)
	}
}

func TestIMAPDelayChangedOnARetiredCopyRaisesItsNoticeOnceTheSendIsReadAgain(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	box.passDelay()
	syncIMAP(t, box.account)
	before := standingNotices(t, box.account)
	box.leaveOnlyARetiredCopy(t)
	change := editCall(t, contracts.ConnectorConfig{}, mailbox.FolderAll, map[string]string{paramID: box.questions(t)[0].ID, paramDelay: "2d"})
	if _, err := followupSet(t.Context(), box.account, change); err != nil {
		t.Fatal(err)
	}
	syncIMAP(t, box.account)
	if standing := standingNotices(t, box.account); len(before) != 1 || len(standing) != 0 {
		t.Fatalf("notices = %v then %v after the change of delay, want one then none", before, standing)
	}
	setExaminable(t, box.account, maxStoredMessages)
	syncIMAP(t, box.account)
	if standing := standingNotices(t, box.account); len(standing) != 1 || standing[0] == before[0] {
		t.Fatalf("notices = %v once the send is read again, want one at the new due time", standing)
	}
}

func TestIMAPUnreadableStateRaisesWithdrawsAndEvictsNothing(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	box.passDelay()
	syncIMAP(t, box.account)
	before := standingNotices(t, box.account)
	if err := os.WriteFile(filepath.Join(box.account.root, imapStateFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	box.account.capacity = 0
	if _, err := passIMAP(t, box.account); !errors.Is(err, ErrIMAPState) {
		t.Fatalf("sync = %v, want ErrIMAPState", err)
	}
	if after := standingNotices(t, box.account); len(before) != 1 || !slices.Equal(after, before) {
		t.Fatalf("notices = %v after the refused pass, want %v unchanged", after, before)
	}
	copies := box.questions(t)
	if len(copies) != 1 {
		t.Fatalf("stored copies of the send = %+v, want it kept", copies)
	}
	if _, err := followups(t.Context(), box.account, contracts.OperationCall{}); !errors.Is(err, ErrIMAPState) {
		t.Fatalf("followups = %v, want ErrIMAPState", err)
	}
	if _, err := followupSet(t.Context(), box.account, editCall(t, contracts.ConnectorConfig{}, mailbox.FolderAll, map[string]string{paramID: copies[0].ID, paramDelay: mailbox.OffValue})); !errors.Is(err, ErrIMAPState) {
		t.Fatalf("followup = %v, want ErrIMAPState", err)
	}
	if rules := followStateOf(t, box.account).Rules; len(rules) != 0 {
		t.Fatalf("rules = %+v after the refused change, want none", rules)
	}
}

func liveOnly(identifiers ...string) mailbox.FollowScope {
	scope := threeDayScope()
	scope.Live = func(message mailbox.Message) bool { return slices.Contains(identifiers, message.ID) }
	return scope
}

func TestARetiredCopyTakesPartInTheChoiceOfTheLatestSend(t *testing.T) {
	base := syncWhen()
	state := mailbox.FollowState{Activated: base.Add(-time.Hour)}
	older := sentFrom("older", "t", base)
	latest := sentFrom("latest", "t", base.Add(time.Hour))
	again := latest
	again.ID = "again"
	cases := map[string]struct {
		messages []mailbox.Message
		live     string
		open     int
	}{
		"latest retired, older live": {messages: []mailbox.Message{latest, older}, live: "older", open: 0},
		"live copy listed first":     {messages: []mailbox.Message{again, latest, older}, live: "again", open: 1},
		"live copy listed last":      {messages: []mailbox.Message{older, latest, again}, live: "again", open: 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			plan := mailbox.PlanFollowups(tc.messages, state, liveOnly(tc.live))
			if len(plan.Open) != tc.open || tc.open == 1 && plan.Open[0].Message.ID != tc.live {
				t.Fatalf("open follow-ups = %+v, want %d, on the live copy", plan.Open, tc.open)
			}
		})
	}
}

func TestARetiredCopyOfAReplyStillAnswers(t *testing.T) {
	base := syncWhen()
	state := mailbox.FollowState{Activated: base.Add(-time.Hour)}
	sent := sentFrom("sent", "t", base)
	reply := mailbox.Message{ID: "reply", Thread: "t", From: friendAddress, Date: base.Add(time.Hour)}
	plan := mailbox.PlanFollowups([]mailbox.Message{sent, reply}, state, liveOnly("sent"))
	if len(plan.Open) != 0 || !slices.Equal(plan.Answered, []string{"sent"}) {
		t.Fatalf("plan = %+v, want the send answered by the retired copy of the reply", plan)
	}
}
