package mailapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMergeMailMetadataKeepsEachMailOnceNewestFirstWithinTheLimit(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := []MailMetadata{{ID: "a", Date: day}, {ID: "b", Date: day.Add(2 * time.Hour)}}
	second := []MailMetadata{{ID: "b", Date: day.Add(2 * time.Hour)}, {ID: "c", Date: day.Add(time.Hour)}}

	got := MergeMailMetadata([][]MailMetadata{first, second}, 10)
	ids := make([]string, 0, len(got))
	for _, mail := range got {
		ids = append(ids, mail.ID)
	}
	if want := []string{"b", "c", "a"}; !equalStrings(ids, want) {
		t.Fatalf("MergeMailMetadata order = %v, want %v", ids, want)
	}

	if capped := MergeMailMetadata([][]MailMetadata{first, second}, 2); len(capped) != 2 || capped[0].ID != "b" {
		t.Fatalf("MergeMailMetadata with limit 2 = %v, want the two newest", capped)
	}
}

func TestMergeMailMetadataNeverExceedsTheBoundOrGoesNegative(t *testing.T) {
	many := make([]MailMetadata, 0, MaxMailSearchResults+5)
	for index := range MaxMailSearchResults + 5 {
		many = append(many, MailMetadata{ID: string(rune('a'+index%26)) + string(rune('A'+index/26))})
	}
	if got := MergeMailMetadata([][]MailMetadata{many}, MaxMailSearchResults+100); len(got) != MaxMailSearchResults {
		t.Fatalf("MergeMailMetadata returned %d mails, want the bound %d", len(got), MaxMailSearchResults)
	}
	if got := MergeMailMetadata([][]MailMetadata{many}, -3); got == nil || len(got) != 0 {
		t.Fatalf("MergeMailMetadata with a negative limit = %v, want an empty non-nil list", got)
	}
}

func TestMergeMailMetadataIsEmptyNotNilWhenNothingMatches(t *testing.T) {
	got := MergeMailMetadata(nil, 10)
	if got == nil {
		t.Fatal("MergeMailMetadata with no batch returned nil, want an empty list")
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "[]" {
		t.Fatalf("empty merge serializes as %s, want []", raw)
	}
}

func TestMergedMailMetadataCarriesNoBody(t *testing.T) {
	raw, err := json.Marshal(MergeMailMetadata([][]MailMetadata{{{ID: "a", Subject: "point"}}}, 5))
	if err != nil {
		t.Fatal(err)
	}
	var mails []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &mails); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"id": true, "thread": true, "subject": true, "from": true, "recipients": true, "date": true}
	for key := range mails[0] {
		if !allowed[key] {
			t.Errorf("merged metadata serializes %q, which is not a metadata field", key)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
