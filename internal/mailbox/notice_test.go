package mailbox

import (
	"slices"
	"testing"
)

func TestAcknowledgeClearsOnlyTheFormThatWasDelivered(t *testing.T) {
	var state NoticeState
	state.Raise(Notice{ID: "follow:1"})
	state.Deliver([]Notice{{ID: "follow:1", Withdraw: true}})
	if state.Acknowledge([]string{"follow:1"}) || len(state.Pending) != 1 {
		t.Fatalf("pending %+v after acknowledging a form never handed over, want the notice kept", state.Pending)
	}
	state.Deliver([]Notice{{ID: "follow:1"}})
	if !state.Acknowledge([]string{"follow:1"}) || len(state.Pending) != 0 {
		t.Fatalf("pending %+v after acknowledging the delivered form, want none", state.Pending)
	}
}

func TestASeenUnreadableNoticeIsNotRaisedAgain(t *testing.T) {
	var state NoticeState
	id := UnreadableNoticeID("m1")
	state.Raise(Notice{ID: id})
	state.Deliver(state.Pending)
	state.Acknowledge([]string{id})
	if state.Raise(Notice{ID: id}) || len(state.Pending) != 0 {
		t.Fatalf("pending %+v after a second raise of a seen notice, want none", state.Pending)
	}
}

func TestUnreadFollowupIsNotWithdrawn(t *testing.T) {
	var state NoticeState
	state.Notified = map[string]string{"send-key": "follow:1"}
	settlement := FollowSettlement{Current: make(map[string]string), stored: make(map[string]bool)}
	if state.WithdrawFollowups(settlement) || state.Notified["send-key"] != "follow:1" {
		t.Fatalf("notified %v after a pass that cannot read the send, want the notice kept", state.Notified)
	}
}

func TestIsUnreadableNoticeMatchesOnlyUnreadableIDs(t *testing.T) {
	if !isUnreadableNotice(UnreadableNoticeID("m1")) || isUnreadableNotice("follow:m1") {
		t.Fatal("isUnreadableNotice does not tell the unreadable notices apart")
	}
}

func TestPruneSeenForgetsOnlyTheMessagesReadableAgain(t *testing.T) {
	state := NoticeState{Seen: []string{UnreadableNoticeID("m1"), UnreadableNoticeID("m2")}}
	if !state.PruneSeen([]string{"m2"}) || !slices.Equal(state.Seen, []string{UnreadableNoticeID("m2")}) {
		t.Fatalf("seen %v once only m2 is unreadable, want its notice alone", state.Seen)
	}
	if state.PruneSeen([]string{"m2"}) {
		t.Fatal("a second prune with nothing to forget reports a change")
	}
}
