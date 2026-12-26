package mail

import (
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestADraftShowsEveryAddressItHolds(t *testing.T) {
	text, err := draftText(testView(t, mailbox.Draft{
		From: "me@example.test", To: "bob@partner.test", Cc: "carl@partner.test", Bcc: "dana@partner.test",
		ReplyTo: "m1", Subject: "Hi", Body: "text",
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"mail.read.from map[Value:me@example.test]",
		"mail.read.to map[Value:bob@partner.test]",
		"mail.read.cc map[Value:carl@partner.test]",
		"mail.read.bcc map[Value:dana@partner.test]",
		"mail.draft.reply map[Value:m1]",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("draft text lacks %q: %q", line, text)
		}
	}
}

func TestADraftOmitsTheEmptyAddressLines(t *testing.T) {
	text, err := draftText(testView(t, mailbox.Draft{To: "bob@partner.test", Subject: "Hi"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mail.read.cc", "mail.read.bcc", "mail.draft.reply", "mail.read.from"} {
		if strings.Contains(text, key) {
			t.Errorf("draft text shows the empty %s: %q", key, text)
		}
	}
}

func TestTheDraftsListingNamesUnreadableDraftsAndSaysWhenCut(t *testing.T) {
	text, err := draftsText(testView(t, []draftSummary{}, draftListing{Truncated: true, Unreadable: []string{"d2", "d3"}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"mail.drafts.unreadable map[ids:d2, d3]", "mail.ls.truncated map[Limit:200]"} {
		if !strings.Contains(text, line) {
			t.Errorf("drafts text lacks %q: %q", line, text)
		}
	}
}

func TestAnEmptyDraftsListingSaysSo(t *testing.T) {
	text, err := draftsText(testView(t, []draftSummary{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if text != "mail.drafts.empty map[Mailbox:work]" {
		t.Errorf("drafts = %q", text)
	}
}

func TestTheDraftsListingShowsTheHiddenRecipients(t *testing.T) {
	text, err := draftsText(testView(t, []draftSummary{{ID: "d1", Cc: "carl@partner.test", Bcc: "dana@partner.test", Subject: "Hi"}}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "  carl@partner.test, dana@partner.test  Hi  ") {
		t.Errorf("drafts = %q, want the copied and hidden recipients", text)
	}
}
