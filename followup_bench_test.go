package mail

import (
	"strconv"
	"testing"
	"time"
)

func BenchmarkFollowupPass(b *testing.B) {
	base := syncWhen()
	messages := make([]Message, 0, 5000)
	for index := range 5000 {
		when := base.Add(time.Duration(index) * time.Minute)
		thread := "thread-" + strconv.Itoa(index%3000)
		if index < 2000 {
			messages = append(messages, sentFrom("s"+strconv.Itoa(index), thread, friendAddress, when))
			continue
		}
		messages = append(messages, Message{ID: "r" + strconv.Itoa(index), Thread: thread, From: friendAddress, Date: when, LabelIDs: []string{gmailInbox}})
	}
	state := followState{
		Activated: base,
		Synced:    base.Add(time.Hour),
		Rules:     make(map[string]followRule),
		Notified:  make(map[string]string),
		Answered:  make(map[string]bool),
	}
	own := ownership{fakeAddress}
	now := base.Add(10 * followDay)
	none := func(Message) bool { return false }
	b.ResetTimer()
	for range b.N {
		plan := planFollowups(messages, own, state, 3*followDay, none)
		_ = plan.due(now, state)
	}
}
