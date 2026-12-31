package mailbox

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
)

// MaxDaySummaries is the number of day summaries kept, the most recent first.
const MaxDaySummaries = 60

// MaxDaySummaryBytes is the largest text of a day summary, in bytes.
const MaxDaySummaryBytes = 8 << 10

var dayPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// DaySummary is the agent's summary of one day: its text, the messages it covers with their domains, and when it was written.
type DaySummary struct {
	Day        string    `json:"day"`
	Text       string    `json:"text"`
	Covered    []string  `json:"covered"`
	Domains    []string  `json:"domains"`
	DomainsCut bool      `json:"domains_cut"`
	Written    time.Time `json:"written"`
}

// DaySet holds at most one summary per day.
type DaySet []DaySummary

// ParseDay reads a day written AAAA-MM-JJ, and reports false when it is not a real date.
func ParseDay(raw string) (string, bool) {
	if !dayPattern.MatchString(raw) {
		return "", false
	}
	if _, err := time.Parse(time.DateOnly, raw); err != nil {
		return "", false
	}
	return raw, true
}

// NewDaySummary builds the summary of the covered messages, and reports false when the text is empty or too large or nothing is covered.
func NewDaySummary(day, text string, covered []Message, written time.Time) (DaySummary, bool) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > MaxDaySummaryBytes || len(covered) == 0 {
		return DaySummary{}, false
	}
	ordered := slices.Clone(covered)
	slices.SortFunc(ordered, func(a, b Message) int {
		return cmp.Or(a.Date.Compare(b.Date), strings.Compare(a.ID, b.ID))
	})
	summary := DaySummary{Day: day, Text: text, Covered: identifiersOf(ordered), Written: written}
	summary.Domains, summary.DomainsCut = coveredDomains(ordered)
	return summary, true
}

// Put replaces the summary of the day of the summary, or adds it.
func (s DaySet) Put(summary DaySummary) DaySet {
	kept := s.Keep(func(other DaySummary) bool { return other.Day != summary.Day })
	return append(kept, summary)
}

// Keep returns the summaries that keep selects, in their order.
func (s DaySet) Keep(keep func(DaySummary) bool) DaySet {
	return slices.DeleteFunc(slices.Clone(s), func(summary DaySummary) bool { return !keep(summary) })
}

// Newest returns at most limit summaries, the most recent day first.
func (s DaySet) Newest(limit int) DaySet {
	newest := slices.Clone(s)
	slices.SortFunc(newest, func(a, b DaySummary) int { return strings.Compare(b.Day, a.Day) })
	if len(newest) > limit {
		newest = newest[:limit]
	}
	return newest
}

// Holds reports whether every message the summary covers is still visible.
func (d DaySummary) Holds(visible map[string]Message) bool {
	return allVisible(d.Covered, visible)
}

// ExcludedBy reports whether an exclusion covers a message of the summary, even one that has left the store.
func (d DaySummary) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.excludesAny(d.Domains, d.DomainsCut)
}
