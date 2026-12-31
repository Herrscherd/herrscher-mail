package mailbox

import (
	"slices"
	"strconv"
	"testing"
)

func TestTheBoxBoundIsCheckedBeforeTheMessageBound(t *testing.T) {
	var set LinkSet
	for index := range MaxLinksPerBox {
		set = append(set, Link{Message: "m1", Type: "project", Target: strconv.Itoa(index)})
	}
	if got := set.Limit("m1"); got != LinkBoxFull {
		t.Fatalf("limit on a full box = %v, want LinkBoxFull", got)
	}
	short := set[:MaxLinksPerMessage]
	if got := short.Limit("m1"); got != LinkMessageFull {
		t.Fatalf("limit on a full message = %v, want LinkMessageFull", got)
	}
	if got := short.Limit("m2"); got != LinkRoom {
		t.Fatalf("limit on another message = %v, want LinkRoom", got)
	}
}

func TestTheNewestLinksComeFirstAndTheSetKeepsItsOrder(t *testing.T) {
	set := LinkSet{{Message: "a", Type: "session", Target: "1"}, {Message: "b", Type: "session", Target: "2"}, {Message: "a", Type: "issue", Target: "3"}}
	if got := set.Newest(); got[0].Target != "3" || got[2].Target != "1" {
		t.Fatalf("newest = %+v, want the last set first", got)
	}
	if set[0].Target != "1" {
		t.Fatal("Newest changed the set it reads")
	}
	if got := set.Of("a"); len(got) != 2 || got[1].Type != "issue" {
		t.Fatalf("links of a = %+v, want both in order", got)
	}
	if index := set.Find("a", "issue", "3"); index != 2 {
		t.Fatalf("find = %d, want 2", index)
	}
	if kept := set.Keep(func(link Link) bool { return link.Message != "b" }); !slices.Equal([]string{kept[0].Target, kept[1].Target}, []string{"1", "3"}) {
		t.Fatalf("keep = %+v, want the links of a", kept)
	}
}
