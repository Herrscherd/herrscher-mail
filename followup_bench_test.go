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
		Answered:  make(map[string]bool),
	}
	scope := followScopeOf(3 * followDay)
	now := base.Add(10 * followDay)
	b.ResetTimer()
	for range b.N {
		plan := planFollowups(messages, state, scope)
		_ = plan.due(now, state)
	}
}
