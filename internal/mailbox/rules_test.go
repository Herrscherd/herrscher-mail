package mailbox

import (
	"slices"
	"testing"
)

func TestRuleSystemLabelIsNotAppliedEvenWhenStoredByHand(t *testing.T) {
	labels := []Label{{ID: "SPAM", Name: "SPAM", Type: "system"}, {ID: "Label_1", Name: "Projets", Type: UserLabelType}}
	rule := Rule{Name: "shop", Actions: []string{"label:SPAM", "unlabel:INBOX", "label:Projets"}}
	edit := rule.edit(labels, Folders{Inbox: "INBOX", Trash: "TRASH", Spam: "SPAM"}, true)
	if !slices.Equal(edit.Add, []string{"Label_1"}) || len(edit.Remove) != 0 {
		t.Errorf("edit = %+v, want only Label_1 added", edit)
	}
}
