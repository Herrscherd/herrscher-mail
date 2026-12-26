package mailbox

import (
	"slices"
	"testing"
	"time"
)

func noon() time.Time {
	return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
}

func TestADueSnoozeIsOneWhoseDateHasCome(t *testing.T) {
	snoozes := Snoozes{
		"now":    noon(),
		"past":   noon().Add(-time.Hour),
		"future": noon().Add(time.Hour),
	}
	var due []string
	for _, snooze := range snoozes.Due(noon()) {
		due = append(due, snooze.ID)
	}
	if !slices.Equal(due, []string{"past", "now"}) {
		t.Fatalf("due %v, want the snooze at now and the one before, not the future one", due)
	}
}

func TestDueSnoozesComeEarliestFirst(t *testing.T) {
	snoozes := Snoozes{
		"late":  noon().Add(-time.Minute),
		"early": noon().Add(-time.Hour),
	}
	due := snoozes.Due(noon())
	if len(due) != 2 || due[0].ID != "early" || due[1].ID != "late" {
		t.Fatalf("due %v, want early then late", due)
	}
}

func TestIsDueAgreesWithTheDateOfTheSnooze(t *testing.T) {
	snoozes := Snoozes{"m1": noon()}
	if !snoozes.IsDue("m1", noon()) {
		t.Fatal("a snooze whose date is now is not due")
	}
	if snoozes.IsDue("m1", noon().Add(-time.Second)) {
		t.Fatal("a snooze whose date is ahead is due")
	}
	if snoozes.IsDue("absent", noon()) {
		t.Fatal("a message that does not wait is due")
	}
}

func TestDoubtfulSnoozesAreThoseBackInTheInboxBeforeTheirDate(t *testing.T) {
	snoozes := Snoozes{
		"ahead":   noon().Add(time.Hour),
		"elapsed": noon().Add(-time.Hour),
		"gone":    noon().Add(time.Hour),
	}
	stored := map[string]Message{
		"ahead":   {ID: "ahead", LabelIDs: []string{"INBOX"}},
		"elapsed": {ID: "elapsed", LabelIDs: []string{"INBOX"}},
	}
	lookup := func(identifier string) (Message, bool) {
		message, indexed := stored[identifier]
		return message, indexed
	}
	got := snoozes.Doubtful(noon(), "INBOX", lookup)
	if !slices.Equal(got, []string{"ahead"}) {
		t.Fatalf("doubtful %v, want only the snooze ahead of its date that is back in the inbox", got)
	}
}

func TestDoubtfulSnoozesLeaveOutMessagesOutsideTheInbox(t *testing.T) {
	snoozes := Snoozes{"m1": noon().Add(time.Hour)}
	lookup := func(string) (Message, bool) { return Message{ID: "m1", LabelIDs: []string{"SENT"}}, true }
	if got := snoozes.Doubtful(noon(), "INBOX", lookup); len(got) != 0 {
		t.Fatalf("doubtful %v for a message outside the inbox, want none", got)
	}
}

func TestForgetSaysWhetherASnoozeWasWaiting(t *testing.T) {
	snoozes := Snoozes{"m1": noon()}
	if snoozes.Forget("absent") {
		t.Fatal("forgetting an absent snooze says something changed")
	}
	if !snoozes.Forget("m1") {
		t.Fatal("forgetting a waiting snooze says nothing changed")
	}
	if snoozes.Holds("m1") {
		t.Fatal("a forgotten snooze still waits")
	}
}

func TestProtectedKeepsEveryWaitingMessage(t *testing.T) {
	snoozes := Snoozes{"m1": noon(), "m2": noon()}
	protected := snoozes.Protected()
	if !protected.Holds("m1") || !protected.Holds("m2") || protected.Holds("m3") {
		t.Fatalf("protected %v, want exactly the waiting messages", protected)
	}
}

func TestAMessageInTheTrashLosesItsSnooze(t *testing.T) {
	trashed := Message{ID: "m1", LabelIDs: []string{"TRASH"}}
	if got := DueAction(trashed, "TRASH", "SPAM"); got != SnoozeDrop {
		t.Fatalf("a due message in the trash gives action %v, want SnoozeDrop", got)
	}
}

func TestAMessageInSpamLosesItsSnooze(t *testing.T) {
	spam := Message{ID: "m1", LabelIDs: []string{"SPAM"}}
	if got := DueAction(spam, "TRASH", "SPAM"); got != SnoozeDrop {
		t.Fatalf("a due message in spam gives action %v, want SnoozeDrop", got)
	}
}

func TestAnyOtherDueMessageReturnsToTheInbox(t *testing.T) {
	kept := Message{ID: "m1", LabelIDs: []string{"SENT"}}
	if got := DueAction(kept, "TRASH", "SPAM"); got != SnoozeRelease {
		t.Fatalf("a due message elsewhere gives action %v, want SnoozeRelease", got)
	}
}
