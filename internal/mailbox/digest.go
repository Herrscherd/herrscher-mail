package mailbox

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"
)

// Bounds of a summary: its text in bytes, its number of points and the bytes of one point.
const (
	MaxDigestBytes  = 8 << 10
	MaxDigestPoints = 20
	MaxPointBytes   = 300
)

// ErrBadDigest refuses a summary that is empty, too long, or has too many or too long points.
var ErrBadDigest = errors.New("a summary holds text, at most 20 points of 300 bytes each and 8 KiB of text")

// Digest is the summary of a thread, written by the agent: its text and points, the messages it covers oldest first, and when it was written.
type Digest struct {
	Thread  string    `json:"thread"`
	Text    string    `json:"text"`
	Points  []string  `json:"points"`
	Covered []string  `json:"covered"`
	Written time.Time `json:"written"`
}

// DigestSet holds at most one summary per thread.
type DigestSet []Digest

// NewDigest checks a summary and keeps its own copies of the points and of the covered identifiers.
func NewDigest(thread, text string, points, covered []string, written time.Time) (Digest, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > MaxDigestBytes || len(points) > MaxDigestPoints || len(covered) == 0 || !pointsFit(points) {
		return Digest{}, ErrBadDigest
	}
	return Digest{Thread: thread, Text: text, Points: append([]string{}, points...), Covered: slices.Clone(covered), Written: written}, nil
}

func pointsFit(points []string) bool {
	return !slices.ContainsFunc(points, func(point string) bool {
		return point == "" || len(point) > MaxPointBytes
	})
}

// SplitPoints reads one point per line, without blank lines.
func SplitPoints(raw string) []string {
	var points []string
	for line := range strings.SplitSeq(raw, "\n") {
		if point := strings.TrimSpace(line); point != "" {
			points = append(points, point)
		}
	}
	return points
}

// CoveredBy lists the messages of the thread up to and including the last one read, oldest first, and reports whether that message is among them.
func CoveredBy(visible []Message, thread, last string) ([]string, bool) {
	members := InThread(visible, thread)
	end := slices.IndexFunc(members, func(message Message) bool { return message.ID == last })
	if end < 0 {
		return nil, false
	}
	covered := make([]string, 0, end+1)
	for index := range members[:end+1] {
		covered = append(covered, members[index].ID)
	}
	return covered, true
}

// InThread lists the messages of a thread, oldest first.
func InThread(messages []Message, thread string) []Message {
	var members []Message
	for index := range messages {
		if messages[index].Thread == thread {
			members = append(members, messages[index])
		}
	}
	slices.SortFunc(members, func(a, b Message) int {
		return cmp.Or(a.Date.Compare(b.Date), strings.Compare(a.ID, b.ID))
	})
	return members
}

// VisibleIndex indexes the visible messages by identifier.
func VisibleIndex(messages []Message) map[string]Message {
	index := make(map[string]Message, len(messages))
	for position := range messages {
		index[messages[position].ID] = messages[position]
	}
	return index
}

// Last returns the identifier of the last message the summary covers.
func (d Digest) Last() string {
	return d.Covered[len(d.Covered)-1]
}

// Holds reports whether every message the summary covers is still visible.
func (d Digest) Holds(visible map[string]Message) bool {
	for _, identifier := range d.Covered {
		if _, found := visible[identifier]; !found {
			return false
		}
	}
	return true
}

// Stale reports whether a visible message of the thread is not covered by the summary.
func (d Digest) Stale(visible map[string]Message) bool {
	for identifier := range visible {
		if visible[identifier].Thread == d.Thread && !slices.Contains(d.Covered, identifier) {
			return true
		}
	}
	return false
}

// Put replaces the summary of the thread of the digest, or adds it.
func (s DigestSet) Put(digest Digest) DigestSet {
	kept := s.Keep(func(other Digest) bool { return other.Thread != digest.Thread })
	return append(kept, digest)
}

// Find returns the summary of a thread.
func (s DigestSet) Find(thread string) (Digest, bool) {
	index := slices.IndexFunc(s, func(digest Digest) bool { return digest.Thread == thread })
	if index < 0 {
		return Digest{}, false
	}
	return s[index], true
}

// Keep returns the summaries that keep selects, in their order.
func (s DigestSet) Keep(keep func(Digest) bool) DigestSet {
	return slices.DeleteFunc(slices.Clone(s), func(digest Digest) bool { return !keep(digest) })
}

// NewestDigestsFirst sorts summaries from the most recently written to the oldest, ties broken by thread.
func NewestDigestsFirst(digests []Digest) {
	slices.SortFunc(digests, func(a, b Digest) int {
		return cmp.Or(b.Written.Compare(a.Written), strings.Compare(a.Thread, b.Thread))
	})
}
