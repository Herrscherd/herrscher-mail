package mail

import (
	"strconv"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func BenchmarkFollowupPass(b *testing.B) {
	base := syncWhen()
	messages := make([]mailbox.Message, 0, 5000)
	for index := range 5000 {
		when := base.Add(time.Duration(index) * time.Minute)
		thread := "thread-" + strconv.Itoa(index%3000)
		if index < 2000 {
			messages = append(messages, sentFrom("s"+strconv.Itoa(index), thread, when))
			continue
		}
		messages = append(messages, mailbox.Message{ID: "r" + strconv.Itoa(index), Thread: thread, From: friendAddress, Date: when, LabelIDs: []string{mailbox.InboxLabel}})
	}
	state := mailbox.FollowState{
		Activated: base,
		Synced:    base.Add(time.Hour),
		Rules:     make(map[string]mailbox.FollowRule),
		Answered:  make(map[string]bool),
	}
	scope := threeDayScope()
	now := base.Add(10 * mailbox.Day)
	b.ResetTimer()
	for range b.N {
		plan := mailbox.PlanFollowups(messages, state, scope)
		_ = plan.Settle(now, state, mailbox.SendKeys(messages), true)
	}
}
