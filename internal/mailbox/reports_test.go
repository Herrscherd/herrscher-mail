package mailbox

import (
	"slices"
	"testing"
	"time"
)

var reportsNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestADueReportIsOneWhoseDateHasCome(t *testing.T) {
	reports := Reports{
		"now":    reportsNow,
		"past":   reportsNow.Add(-time.Hour),
		"future": reportsNow.Add(time.Hour),
	}
	var due []string
	for _, report := range reports.Due(reportsNow) {
		due = append(due, report.ID)
	}
	if !slices.Equal(due, []string{"past", "now"}) {
		t.Fatalf("due %v, want the report at now and the one before, not the future one", due)
	}
}

func TestDueReportsComeEarliestFirst(t *testing.T) {
	reports := Reports{
		"late":  reportsNow.Add(-time.Minute),
		"early": reportsNow.Add(-time.Hour),
	}
	due := reports.Due(reportsNow)
	if len(due) != 2 || due[0].ID != "early" || due[1].ID != "late" {
		t.Fatalf("due %v, want early then late", due)
	}
}

func TestIsDueAgreesWithTheDateOfTheReport(t *testing.T) {
	reports := Reports{"m1": reportsNow}
	if !reports.IsDue("m1", reportsNow) {
		t.Fatal("a report whose date is now is not due")
	}
	if reports.IsDue("m1", reportsNow.Add(-time.Second)) {
		t.Fatal("a report whose date is ahead is due")
	}
	if reports.IsDue("absent", reportsNow) {
		t.Fatal("a message that does not wait is due")
	}
}

func TestDoubtfulReportsAreThoseBackInTheInboxBeforeTheirDate(t *testing.T) {
	reports := Reports{
		"ahead":   reportsNow.Add(time.Hour),
		"elapsed": reportsNow.Add(-time.Hour),
		"gone":    reportsNow.Add(time.Hour),
	}
	stored := map[string]Message{
		"ahead":   {ID: "ahead", LabelIDs: []string{"INBOX"}},
		"elapsed": {ID: "elapsed", LabelIDs: []string{"INBOX"}},
	}
	lookup := func(identifier string) (Message, bool) {
		message, indexed := stored[identifier]
		return message, indexed
	}
	got := reports.Doubtful(reportsNow, "INBOX", lookup)
	if !slices.Equal(got, []string{"ahead"}) {
		t.Fatalf("doubtful %v, want only the report ahead of its date that is back in the inbox", got)
	}
}

func TestDoubtfulReportsLeaveOutMessagesOutsideTheInbox(t *testing.T) {
	reports := Reports{"m1": reportsNow.Add(time.Hour)}
	lookup := func(string) (Message, bool) { return Message{ID: "m1", LabelIDs: []string{"SENT"}}, true }
	if got := reports.Doubtful(reportsNow, "INBOX", lookup); len(got) != 0 {
		t.Fatalf("doubtful %v for a message outside the inbox, want none", got)
	}
}

func TestForgetSaysWhetherAReportWasWaiting(t *testing.T) {
	reports := Reports{"m1": reportsNow}
	if reports.Forget("absent") {
		t.Fatal("forgetting an absent report says something changed")
	}
	if !reports.Forget("m1") {
		t.Fatal("forgetting a waiting report says nothing changed")
	}
	if reports.Holds("m1") {
		t.Fatal("a forgotten report still waits")
	}
}

func TestProtectedKeepsEveryWaitingMessage(t *testing.T) {
	reports := Reports{"m1": reportsNow, "m2": reportsNow}
	protected := reports.Protected()
	if !protected.Holds("m1") || !protected.Holds("m2") || protected.Holds("m3") {
		t.Fatalf("protected %v, want exactly the waiting messages", protected)
	}
}

func TestAMessageInTheTrashLosesItsReport(t *testing.T) {
	trashed := Message{ID: "m1", LabelIDs: []string{"TRASH"}}
	if got := DueAction(trashed, "TRASH", "SPAM"); got != ReportDrop {
		t.Fatalf("a due message in the trash gives action %v, want ReportDrop", got)
	}
}

func TestAMessageInSpamLosesItsReport(t *testing.T) {
	spam := Message{ID: "m1", LabelIDs: []string{"SPAM"}}
	if got := DueAction(spam, "TRASH", "SPAM"); got != ReportDrop {
		t.Fatalf("a due message in spam gives action %v, want ReportDrop", got)
	}
}

func TestAnyOtherDueMessageReturnsToTheInbox(t *testing.T) {
	kept := Message{ID: "m1", LabelIDs: []string{"SENT"}}
	if got := DueAction(kept, "TRASH", "SPAM"); got != ReportRelease {
		t.Fatalf("a due message elsewhere gives action %v, want ReportRelease", got)
	}
}
