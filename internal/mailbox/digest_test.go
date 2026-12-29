package mailbox

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestASummaryIsRefusedWhenEmptyOrOutOfBounds(t *testing.T) {
	covered := messagesNamed("a")
	long := strings.Repeat("x", MaxDigestBytes+1)
	tooManyPoints := make([]string, MaxDigestPoints+1)
	for index := range tooManyPoints {
		tooManyPoints[index] = "p"
	}
	cases := map[string]struct {
		text    string
		points  []string
		covered []Message
	}{
		"empty text":      {text: " \t\n", covered: covered},
		"text too long":   {text: long, covered: covered},
		"too many points": {text: "ok", points: tooManyPoints, covered: covered},
		"point too long":  {text: "ok", points: []string{strings.Repeat("y", MaxPointBytes+1)}, covered: covered},
		"nothing covered": {text: "ok"},
	}
	for name, testCase := range cases {
		if digest, fits := NewDigest("t", testCase.text, testCase.points, testCase.covered, time.Time{}); fits {
			t.Errorf("%s: digest = %+v, want it refused", name, digest)
		}
	}
}

func TestANewDigestKeepsItsOwnCopies(t *testing.T) {
	points := []string{"un"}
	covered := messagesNamed("a", "b")
	digest, fits := NewDigest("t", "texte", points, covered, time.Time{})
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	points[0] = "changé"
	covered[1].ID = "changé"
	if digest.Points[0] != "un" || digest.Covered[1] != "b" || digest.Last() != "b" {
		t.Fatalf("digest = %+v, want copies that ignore later changes", digest)
	}
}

func TestADigestWithoutPointsHoldsAnEmptyList(t *testing.T) {
	digest, fits := NewDigest("t", "texte", nil, messagesNamed("a"), time.Time{})
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	encoded, err := json.Marshal(digest)
	if err != nil || !strings.Contains(string(encoded), `"points":[]`) {
		t.Fatalf("digest = %s, %v, want an empty list of points", encoded, err)
	}
}

func TestCoveredByListsTheThreadUpToTheLastReadOldestFirst(t *testing.T) {
	base := time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
	visible := []Message{
		{ID: "c", Thread: "t", Date: base.Add(2 * time.Minute)},
		{ID: "a", Thread: "t", Date: base},
		{ID: "x", Thread: "other", Date: base},
		{ID: "b", Thread: "t", Date: base.Add(time.Minute)},
	}
	covered, found := CoveredBy(visible, "t", "b")
	if !found || !slices.Equal(namesOf(covered), []string{"a", "b"}) {
		t.Fatalf("CoveredBy = %v, %v, want a then b", namesOf(covered), found)
	}
	if _, found := CoveredBy(visible, "t", "x"); found {
		t.Fatal("a message of another thread is reported as covered")
	}
}

func TestAStaleSummaryMissesAVisibleMessageOfItsThread(t *testing.T) {
	digest, fits := NewDigest("t", "texte", nil, messagesNamed("a", "b"), time.Time{})
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	visible := VisibleIndex([]Message{{ID: "a", Thread: "t"}, {ID: "b", Thread: "t"}})
	if digest.Stale(visible) || !digest.Holds(visible) {
		t.Fatal("a summary covering every visible message of its thread is stale or does not hold")
	}
	visible["c"] = Message{ID: "c", Thread: "t"}
	if !digest.Stale(visible) {
		t.Fatal("a summary that misses a visible message of its thread is not stale")
	}
	visible["other"] = Message{ID: "other", Thread: "autre"}
	delete(visible, "c")
	if digest.Stale(visible) {
		t.Fatal("a message of another thread makes the summary stale")
	}
}

func TestASummaryHidesWhenACoveredMessageIsNoLongerVisible(t *testing.T) {
	digest, fits := NewDigest("t", "texte", nil, messagesNamed("a", "b"), time.Time{})
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	if digest.Holds(VisibleIndex([]Message{{ID: "a", Thread: "t"}})) {
		t.Fatal("a summary whose covered message is gone still holds")
	}
}

func TestPutReplacesTheSummaryOfAThreadAndFindFollows(t *testing.T) {
	first := digestOf(t, "t", "premier", messagesNamed("a"))
	second := digestOf(t, "t", "second", messagesNamed("a", "b"))
	other := digestOf(t, "u", "autre", messagesNamed("z"))
	set := DigestSet{first, other}.Put(second)
	if len(set) != 2 {
		t.Fatalf("set = %+v, want one summary per thread", set)
	}
	if found, ok := set.Find("t"); !ok || found.Text != "second" {
		t.Fatalf("Find(t) = %+v, %v, want the replacement", found, ok)
	}
}

func TestSummariesSortNewestFirst(t *testing.T) {
	base := time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
	older := digestWritten(t, "a", base)
	newer := digestWritten(t, "b", base.Add(time.Hour))
	digests := []Digest{older, newer}
	NewestDigestsFirst(digests)
	if digests[0].Thread != "b" {
		t.Fatalf("order = %s first, want the newest", digests[0].Thread)
	}
}

func TestSplitPointsDropsBlankLines(t *testing.T) {
	if got := SplitPoints("  un \n\n\tdeux\n  "); !slices.Equal(got, []string{"un", "deux"}) {
		t.Fatalf("SplitPoints = %q", got)
	}
}

func digestOf(t *testing.T, thread, text string, covered []Message) Digest {
	t.Helper()
	digest, fits := NewDigest(thread, text, nil, covered, time.Time{})
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	return digest
}

func digestWritten(t *testing.T, thread string, written time.Time) Digest {
	t.Helper()
	digest, fits := NewDigest(thread, "texte", nil, messagesNamed("1"), written)
	if !fits {
		t.Fatal("a valid summary is refused")
	}
	return digest
}

func messagesNamed(names ...string) []Message {
	messages := make([]Message, 0, len(names))
	for _, name := range names {
		messages = append(messages, Message{ID: name})
	}
	return messages
}

func namesOf(messages []Message) []string {
	names := make([]string, 0, len(messages))
	for index := range messages {
		names = append(names, messages[index].ID)
	}
	return names
}

func TestMessagesOfTheSameDateAreOrderedByIdentifier(t *testing.T) {
	when := time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)
	visible := []Message{{ID: "c", Thread: "t", Date: when}, {ID: "a", Thread: "t", Date: when}, {ID: "b", Thread: "t", Date: when}}
	if order := namesOf(InThread(visible, "t")); !slices.Equal(order, []string{"a", "b", "c"}) {
		t.Fatalf("thread = %v, want the identifiers in order", order)
	}
	if covered, found := CoveredBy(visible, "t", "b"); !found || !slices.Equal(namesOf(covered), []string{"a", "b"}) {
		t.Fatalf("CoveredBy = %v, %v, want a then b", namesOf(covered), found)
	}
}

func TestASummaryIsExcludedByTheDomainsOfItsMessages(t *testing.T) {
	covered := []Message{{ID: "a", Domains: []string{"example.test", "bank.example"}}, {ID: "b", Domains: []string{"example.test"}}}
	digest, fits := NewDigest("t", "texte", nil, covered, time.Time{})
	cut, cutFits := NewDigest("t", "texte", nil, []Message{{ID: "a", DomainsCut: true}, {ID: "b"}}, time.Time{})
	if !fits || !cutFits {
		t.Fatal("a valid summary is refused")
	}
	for domain, want := range map[string]bool{"bank.example": true, "other.example": false, "": false} {
		exclusions, err := ParseExclusions(domain)
		if err != nil {
			t.Fatal(err)
		}
		if got := digest.ExcludedBy(exclusions); got != want {
			t.Errorf("excluded by %q = %v, want %v", domain, got, want)
		}
		if got := cut.ExcludedBy(exclusions); got != (domain != "") {
			t.Errorf("cut domains excluded by %q = %v, want any exclusion to cover them", domain, got)
		}
	}
}
