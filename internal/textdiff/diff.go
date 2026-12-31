// Package textdiff lists the lines that change between two texts, within bounds on lines and output.
package textdiff

import (
	"errors"
	"strings"
)

// MaxLines is the most lines of each side that Between compares.
const MaxLines = 2000

// ErrTooLong reports a side with more lines than Between compares.
var ErrTooLong = errors.New("the text has more lines than a line diff compares")

// Diff is the changed lines of two texts, each marked "- " when removed or "+ " when added.
type Diff struct {
	Text string
	Cut  bool
}

// Between returns the lines removed and added from before to after, cut at limit bytes when Cut is set.
func Between(before, after string, limit int) (Diff, error) {
	old := splitLines(before)
	fresh := splitLines(after)
	if len(old) > MaxLines || len(fresh) > MaxLines {
		return Diff{}, ErrTooLong
	}
	prefix := 0
	for prefix < len(old) && prefix < len(fresh) && old[prefix] == fresh[prefix] {
		prefix++
	}
	old, fresh = old[prefix:], fresh[prefix:]
	suffix := 0
	for suffix < len(old) && suffix < len(fresh) && old[len(old)-1-suffix] == fresh[len(fresh)-1-suffix] {
		suffix++
	}
	old, fresh = old[:len(old)-suffix], fresh[:len(fresh)-suffix]
	return walk(old, fresh, limit), nil
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")
}

func walk(old, fresh []string, limit int) Diff {
	common := lengths(old, fresh)
	width := len(fresh) + 1
	var out strings.Builder
	emit := func(marker, line string) bool {
		if out.Len()+len(marker)+len(line)+1 > limit {
			return false
		}
		_, _ = out.WriteString(marker + line + "\n")
		return true
	}
	oldAt, newAt := 0, 0
	for oldAt < len(old) || newAt < len(fresh) {
		switch {
		case oldAt < len(old) && newAt < len(fresh) && old[oldAt] == fresh[newAt]:
			oldAt++
			newAt++
		case newAt == len(fresh) || (oldAt < len(old) && common[(oldAt+1)*width+newAt] >= common[oldAt*width+newAt+1]):
			if !emit("- ", old[oldAt]) {
				return Diff{Text: trimmed(out.String()), Cut: true}
			}
			oldAt++
		default:
			if !emit("+ ", fresh[newAt]) {
				return Diff{Text: trimmed(out.String()), Cut: true}
			}
			newAt++
		}
	}
	return Diff{Text: trimmed(out.String())}
}

func lengths(old, fresh []string) []int32 {
	width := len(fresh) + 1
	table := make([]int32, (len(old)+1)*width)
	for oldAt := len(old) - 1; oldAt >= 0; oldAt-- {
		for newAt := len(fresh) - 1; newAt >= 0; newAt-- {
			if old[oldAt] == fresh[newAt] {
				table[oldAt*width+newAt] = table[(oldAt+1)*width+newAt+1] + 1
			} else {
				table[oldAt*width+newAt] = max(table[(oldAt+1)*width+newAt], table[oldAt*width+newAt+1])
			}
		}
	}
	return table
}

func trimmed(text string) string {
	return strings.TrimSuffix(text, "\n")
}
