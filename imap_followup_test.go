package mail

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	imapSentRoot   = "<question@example.test>"
	imapAlias      = "contact@example.test"
	imapPlainType  = "text/plain; charset=utf-8"
	imapReportType = `Multipart/Report; report-type=delivery-status; boundary="cut"`
)

type imapFollowBox struct {
	fake    *fakeIMAP
	account *account
	inbox   *fakeIMAPFolder
	sent    *fakeIMAPFolder
	now     time.Time
	sentAt  time.Time
}

func newIMAPFollowBox(t *testing.T, aliases string) *imapFollowBox {
	t.Helper()
	fake := newFakeIMAP(t, true, false)
	box := &imapFollowBox{fake: fake, inbox: fake.addFolder("INBOX", `\HasNoChildren`), now: syncWhen()}
	box.sent = fake.addFolder("Sent", `\HasNoChildren \Sent`)
	box.account = imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf, settingFollowup: "3d", settingAliases: aliases}), fakeIMAPPassword)
	box.account.clock = followClock(&box.now)
	syncIMAP(t, box.account)
	box.sentAt = box.now.Add(time.Hour)
	fake.add(box.sent, threadedRaw(fakeIMAPUser, friendAddress, imapSentRoot, "", imapPlainType, box.sentAt), imapFlagSeen)
	box.now = box.sentAt.Add(time.Minute)
	syncIMAP(t, box.account)
	return box
}

func threadedRaw(from, to, messageID, extra, contentType string, when time.Time) string {
	return fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Question\r\nDate: %s\r\nMessage-ID: %s\r\n%sContent-Type: %s\r\n\r\nBonjour\r\n", from, to, when.Format(time.RFC1123Z), messageID, extra, contentType)
}

func (b *imapFollowBox) replyRaw(from, extra, contentType string) string {
	return threadedRaw(from, fakeIMAPUser, "<"+from+">", "References: "+imapSentRoot+"\r\n"+extra, contentType, b.sentAt.Add(time.Hour))
}

func (b *imapFollowBox) followNotices(t *testing.T) []mailbox.Notice {
	t.Helper()
	state, err := syncIMAP(t, b.account).Notices()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(state.Pending, func(notice mailbox.Notice) bool { return notice.Key != keyNoticeFollowup })
}

func TestIMAPSendWithoutAPersonalReplyRaisesANoticeThatAReplyWithdraws(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	box.fake.add(box.inbox, box.replyRaw("relay@mail.example", "", imapReportType))
	box.fake.add(box.inbox, box.replyRaw("away@mail.example", "Auto-Submitted: auto-replied\r\n", imapPlainType))
	box.now = box.sentAt.Add(3*mailbox.Day - time.Minute)
	if notices := box.followNotices(t); len(notices) != 0 {
		t.Fatalf("notices before the delay = %+v, want none", notices)
	}
	box.now = box.sentAt.Add(3*mailbox.Day + time.Minute)
	notices := box.followNotices(t)
	if len(notices) != 1 || notices[0].Withdraw || notices[0].Params[paramTo] != friendAddress {
		t.Fatalf("notices after a bounce and an automatic reply = %+v, want one follow-up notice", notices)
	}
	box.fake.add(box.inbox, box.replyRaw(friendAddress, "", imapPlainType))
	if left := box.followNotices(t); slices.ContainsFunc(left, func(notice mailbox.Notice) bool { return !notice.Withdraw }) {
		t.Fatalf("notices after the reply = %+v, want none standing", left)
	}
}

func TestIMAPReplyTheServerDoesNotReturnYetRaisesNoNotice(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	box.fake.dropBody(box.fake.add(box.inbox, box.replyRaw(friendAddress, "", imapPlainType)))
	box.now = box.sentAt.Add(3*mailbox.Day + time.Minute)
	if notices := box.followNotices(t); len(notices) != 0 {
		t.Fatalf("notices while a message could not be read = %+v, want none", notices)
	}
}

func TestIMAPReplyBeyondABoundedPassRaisesNoNotice(t *testing.T) {
	box := newIMAPFollowBox(t, "")
	later := box.fake.addFolder("Suivi", `\HasNoChildren`)
	box.fake.add(later, box.replyRaw(friendAddress, "", imapPlainType))
	for index := range imapPassMessages {
		box.fake.add(box.inbox, fakeRawFrom("alice@example.test", fmt.Sprintf("Bulk%d", index), "hi"))
	}
	box.now = box.sentAt.Add(3*mailbox.Day + time.Minute)
	if notices := box.followNotices(t); len(notices) != 0 {
		t.Fatalf("notices after a pass that stopped before the folder of the reply = %+v, want none", notices)
	}
	if notices := box.followNotices(t); len(notices) != 0 {
		t.Fatalf("notices once the reply is read = %+v, want none", notices)
	}
}

func TestIMAPSendFromAnAliasIsTracked(t *testing.T) {
	box := newIMAPFollowBox(t, "other@example.test, Contact@Example.test")
	box.fake.add(box.sent, threadedRaw(imapAlias, "bob@partner.test", "<alias@example.test>", "", imapPlainType, box.sentAt), imapFlagSeen)
	box.now = box.sentAt.Add(3*mailbox.Day + time.Minute)
	if notices := box.followNotices(t); !slices.ContainsFunc(notices, func(notice mailbox.Notice) bool {
		return !notice.Withdraw && notice.Params[paramTo] == "bob@partner.test"
	}) {
		t.Fatalf("notices = %+v, want one for the send that left from an alias", notices)
	}
	if _, err := box.account.chooseSender(imapAlias); !errors.Is(err, ErrUnknownSender) {
		t.Fatalf("choosing the alias as sender = %v, want ErrUnknownSender: the setting grants no sender", err)
	}
}

func TestIMAPMessageFromAnAliasIsNotAReply(t *testing.T) {
	box := newIMAPFollowBox(t, imapAlias)
	box.fake.add(box.inbox, box.replyRaw(imapAlias, "", imapPlainType))
	box.now = box.sentAt.Add(3*mailbox.Day + time.Minute)
	notices := box.followNotices(t)
	if len(notices) != 1 || notices[0].Withdraw || notices[0].Params[paramTo] != friendAddress {
		t.Fatalf("notices after a message from an alias in the thread = %+v, want one follow-up notice", notices)
	}
}
