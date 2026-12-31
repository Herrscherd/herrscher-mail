package mailbox

import (
	"slices"
	"testing"
)

func TestALinkWarnsOnlyWhenARecipientCanReachIt(t *testing.T) {
	linked := Draft{To: "bob@partner.test", Cc: "carl@partner.test", Attachments: []DraftAttachment{{Name: "a.pdf", Link: true}}}
	alerts := DraftAlerts(linked, "me@example.test")
	idx := slices.IndexFunc(alerts, func(item Alert) bool { return item.Code == AlertLinkAccess })
	if idx < 0 || alerts[idx].Addresses != "bob@partner.test, carl@partner.test" {
		t.Fatalf("alerts = %+v, want the link warning with both recipients", alerts)
	}
	plain := Draft{To: "bob@partner.test", Attachments: []DraftAttachment{{Name: "a.pdf"}}}
	if slices.ContainsFunc(DraftAlerts(plain, "me@example.test"), func(item Alert) bool { return item.Code == AlertLinkAccess }) {
		t.Fatal("an attachment raised the link warning")
	}
	bare := Draft{Attachments: []DraftAttachment{{Name: "a.pdf", Link: true}}}
	if slices.ContainsFunc(DraftAlerts(bare, "me@example.test"), func(item Alert) bool { return item.Code == AlertLinkAccess }) {
		t.Fatal("a link without recipients raised the link warning")
	}
}
