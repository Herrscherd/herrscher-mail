package mailbox

import (
	"strings"
	"testing"
	"time"
)

func TestANewTriageKeepsOneLineOfAtMostTheReasonBound(t *testing.T) {
	when := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	if _, ok := NewTriage("m1", "maybe", "", when); ok {
		t.Fatal("an unknown answer was accepted")
	}
	if _, ok := NewTriage("m1", AnswerReply, "deux\nlignes", when); ok {
		t.Fatal("a reason on two lines was accepted")
	}
	if _, ok := NewTriage("m1", AnswerReply, strings.Repeat("x", MaxPointBytes+1), when); ok {
		t.Fatal("a reason over the bound was accepted")
	}
	decision, ok := NewTriage("m1", AnswerNone, "  pour info  ", when)
	if !ok || decision.Reason != "pour info" || decision.Answer != AnswerNone {
		t.Fatalf("decision = %+v, %v, want the trimmed reason", decision, ok)
	}
}

func TestAnAnswerCountsOnlyWhenTheBoxWroteAfterTheMessage(t *testing.T) {
	received := Message{ID: "r", Thread: "t", From: "friend@mail.example", Date: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)}
	own := Ownership{"me@example.test"}
	thirdParty := Message{ID: "x", Thread: "t", From: "friend@mail.example", Date: received.Date.Add(time.Minute)}
	mine := Message{ID: "y", Thread: "t", From: "me@example.test", Date: received.Date.Add(2 * time.Minute)}
	earlier := Message{ID: "z", Thread: "t", From: "me@example.test", Date: received.Date.Add(-time.Minute)}
	other := Message{ID: "w", Thread: "u", From: "me@example.test", Date: received.Date.Add(3 * time.Minute)}
	if own.AnsweredBy([]Message{thirdParty, earlier, other}, received) {
		t.Fatal("a third party's message, an earlier one or another thread counted as an answer")
	}
	if !own.AnsweredBy([]Message{thirdParty, mine}, received) {
		t.Fatal("a message the box wrote after the received one did not count as an answer")
	}
}

func TestTheDaySummariesAreBoundedAndNewestFirst(t *testing.T) {
	when := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	if _, ok := ParseDay("2026-02-29"); ok {
		t.Fatal("a day that does not exist was accepted")
	}
	if day, ok := ParseDay("2026-12-30"); !ok || day != "2026-12-30" {
		t.Fatalf("ParseDay = %q, %v, want the real day", day, ok)
	}
	if _, ok := NewDaySummary("2026-12-30", "  ", []Message{{ID: "m"}}, when); ok {
		t.Fatal("a blank text was accepted")
	}
	if _, ok := NewDaySummary("2026-12-30", "texte", nil, when); ok {
		t.Fatal("a summary of no message was accepted")
	}
	set := DaySet{}
	for _, day := range []string{"2026-12-01", "2026-12-03", "2026-12-02"} {
		set = set.Put(DaySummary{Day: day, Text: "x"})
	}
	newest := set.Newest(2)
	if len(newest) != 2 || newest[0].Day != "2026-12-03" || newest[1].Day != "2026-12-02" {
		t.Fatalf("newest = %+v, want 12-03 then 12-02", newest)
	}
}
