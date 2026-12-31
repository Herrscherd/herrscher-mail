package mailbox

import (
	"testing"
	"time"
)

func TestVersionKeyIgnoresATrailingVersionMarker(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"Budget.xlsx", "budget.xlsx"},
		{"budget_v2.xlsx", "budget.xlsx"},
		{"budget v3.xlsx", "budget.xlsx"},
		{"budget-final.xlsx", "budget.xlsx"},
		{"budget (1).xlsx", "budget.xlsx"},
		{"budget(2).xlsx", "budget.xlsx"},
		{"budget.v4.xlsx", "budget.xlsx"},
		{"budget_v2 final.xlsx", "budget.xlsx"},
		{"semifinal.xlsx", "semifinal.xlsx"},
		{"budget2.xlsx", "budget2.xlsx"},
		{"v2.pdf", "v2.pdf"},
		{"budget_v2.pdf", "budget.pdf"},
		{"budget_v2.PDF", "budget.pdf"},
		{"budget_v2", "budget"},
		{"budget_vx.pdf", "budget_vx.pdf"},
		{".v2", ".v2"},
		{"notes_v2.tar.gz", "notes_v2.tar.gz"},
	}
	for _, tc := range cases {
		if got := VersionKey(tc.name); got != tc.want {
			t.Errorf("VersionKey(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFindPreviousTakesTheSameThreadBeforeTheSender(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	current := Message{ID: "now", Thread: "t1", From: "Ana <ana@shop.example>", Date: day.AddDate(0, 0, 5)}
	otherThread := Message{
		ID: "other", Thread: "t2", From: "Ana <ana@shop.example>", Date: day.AddDate(0, 0, 4),
		Attachments: []Attachment{{Part: "2", Name: "devis.pdf"}},
	}
	sameThread := Message{
		ID: "old", Thread: "t1", From: "Bob <bob@shop.example>", Date: day,
		Attachments: []Attachment{{Part: "2", Name: "Devis_v1.pdf"}},
	}
	found, ok := FindPrevious(current, VersionKey("devis_v2.pdf"), []Message{otherThread, sameThread})
	if !ok || found.Message.ID != "old" || found.Attachment.Part != "2" {
		t.Fatalf("FindPrevious = %+v, %t, want the same-thread message old", found, ok)
	}
}

func TestFindPreviousFallsBackToTheSenderAndTakesTheNewest(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	current := Message{ID: "now", Thread: "t9", From: "ana@shop.example", Date: day.AddDate(0, 0, 9)}
	older := Message{
		ID: "a", Thread: "t1", From: "Ana <ANA@shop.example>", Date: day,
		Attachments: []Attachment{{Part: "1", Name: "plan.docx"}},
	}
	newer := Message{
		ID: "b", Thread: "t2", From: "ana@shop.example", Date: day.AddDate(0, 0, 3),
		Attachments: []Attachment{{Part: "1", Name: "PLAN (1).docx"}},
	}
	found, ok := FindPrevious(current, VersionKey("plan.docx"), []Message{older, newer})
	if !ok || found.Message.ID != "b" {
		t.Fatalf("FindPrevious = %+v, %t, want the newest sender message b", found, ok)
	}
}

func TestFindPreviousIgnoresLaterMessagesAndOtherSenders(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	current := Message{
		ID: "now", Thread: "t1", From: "ana@shop.example", Date: day,
		Attachments: []Attachment{{Part: "1", Name: "plan.docx"}},
	}
	later := Message{
		ID: "later", Thread: "t1", From: "ana@shop.example", Date: day.AddDate(0, 0, 1),
		Attachments: []Attachment{{Part: "1", Name: "plan.docx"}},
	}
	stranger := Message{
		ID: "x", Thread: "t7", From: "bob@shop.example", Date: day.AddDate(0, 0, -1),
		Attachments: []Attachment{{Part: "1", Name: "plan.docx"}},
	}
	if _, ok := FindPrevious(current, VersionKey("plan.docx"), []Message{later, stranger}); ok {
		t.Fatal("FindPrevious found a version among later or foreign messages, want none")
	}
}

func TestFindPreviousNeedsTheSameFileName(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	current := Message{ID: "now", Thread: "t1", From: "ana@shop.example", Date: day.AddDate(0, 0, 1)}
	older := Message{
		ID: "old", Thread: "t1", From: "ana@shop.example", Date: day,
		Attachments: []Attachment{{Part: "1", Name: "photo.jpg"}},
	}
	if _, ok := FindPrevious(current, VersionKey("plan.docx"), []Message{older}); ok {
		t.Fatal("FindPrevious matched a different file name, want none")
	}
}

func TestFindPreviousSkipsAMessageWithoutAFromAddress(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	current := Message{ID: "now", Thread: "t1", From: "not an address", Date: day.AddDate(0, 0, 1)}
	older := Message{
		ID: "old", Thread: "t2", From: "not an address", Date: day,
		Attachments: []Attachment{{Part: "1", Name: "plan.docx"}},
	}
	if _, ok := FindPrevious(current, VersionKey("plan.docx"), []Message{older}); ok {
		t.Fatal("FindPrevious matched on an unreadable sender, want none")
	}
}

func TestFindPreviousNeverTakesACopyOfTheMessageItself(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	files := []Attachment{{Part: "1", Name: "plan.docx"}}
	current := Message{ID: "a", MessageID: "<now@shop.example>", Thread: "t1", From: "ana@shop.example", Date: day, Attachments: files}
	twin := current
	twin.ID = "b"
	if found, ok := FindPrevious(current, VersionKey("plan.docx"), []Message{current, twin}); ok {
		t.Fatalf("FindPrevious = %s, want no version in a copy of the same message", found.Message.ID)
	}
}

func TestFindPreviousAtTheSameDateTakesTheGreaterIdentifierAsEarlier(t *testing.T) {
	day := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	files := []Attachment{{Part: "1", Name: "plan.docx"}}
	first := Message{ID: "a", Thread: "t1", Date: day, Attachments: files}
	second := Message{ID: "b", Thread: "t1", Date: day, Attachments: files}
	both := []Message{first, second}
	if found, ok := FindPrevious(first, "plan.docx", both); !ok || found.Message.ID != "b" {
		t.Fatalf("FindPrevious(a) = %+v, %t, want b", found, ok)
	}
	if found, ok := FindPrevious(second, "plan.docx", both); ok {
		t.Fatalf("FindPrevious(b) = %s, want none: two messages are never each other's previous version", found.Message.ID)
	}
}
