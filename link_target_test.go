package mail

import (
	"errors"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheTargetFormsAreNormalizedOrRefused(t *testing.T) {
	cases := []struct {
		kind, raw, want string
		refused         error
	}{
		{kind: linkSession, raw: "abc-123", want: "abc-123"},
		{kind: linkSession, raw: "two words", refused: ErrBadSessionLink},
		{kind: linkSession, raw: "", refused: ErrBadSessionLink},
		{kind: linkIssue, raw: "owner/repo#007", want: "owner/repo#7"},
		{kind: linkIssue, raw: "https://github.com/owner/repo/issues/12", want: "owner/repo#12"},
		{kind: linkIssue, raw: "https://github.com/owner/repo/pull/12", want: "owner/repo#12"},
		{kind: linkIssue, raw: "https://github.com/owner/repo/issues/12?x=1", refused: ErrBadIssueLink},
		{kind: linkIssue, raw: "https://github.com/owner/repo/issues/0", refused: ErrBadIssueLink},
		{kind: linkIssue, raw: "http://github.com/owner/repo/issues/1", refused: ErrBadIssueLink},
		{kind: linkIssue, raw: "owner/repo", refused: ErrBadIssueLink},
		{kind: linkIssue, raw: "https://tracker.example/team/tickets/42", refused: ErrBadIssueLink},
		{kind: linkIssue, raw: "https://tracker.example/team/issues/42", want: "https://tracker.example/team/issues/42"},
		{kind: linkEvent, raw: "work:evt123", want: "work:evt123"},
		{kind: linkEvent, raw: "work:", refused: ErrBadEventLink},
		{kind: linkEvent, raw: "work", refused: ErrBadEventLink},
		{kind: linkEvent, raw: "work:evt 1", refused: ErrBadEventLink},
		{kind: linkDrive, raw: "main:Projects/2026", want: "main:Projects/2026"},
		{kind: linkDrive, raw: "main:Projects//x/", want: "main:Projects/x"},
		{kind: linkDrive, raw: "main:../secret", refused: ErrBadDriveLink},
		{kind: linkDrive, raw: "main:a/../b", refused: ErrBadDriveLink},
		{kind: linkDrive, raw: "main:/absolute", refused: ErrBadDriveLink},
		{kind: linkDrive, raw: "main:.", refused: ErrBadDriveLink},
		{kind: linkDrive, raw: "main:", refused: ErrBadDriveLink},
		{kind: linkProject, raw: "  Mon projet ", want: "Mon projet"},
		{kind: linkProject, raw: "", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "a\nb", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "a\u200bb", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "\U0001F469\u200d\U0001F4BB outils", want: "\U0001F469\u200d\U0001F4BB outils"},
		{kind: linkProject, raw: "pay\u200dpal", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "pay\u200d\u00a9", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "\u200d\U0001F4BB", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "\U0001F3F3\ufe0f\u200d\U0001F308", want: "\U0001F3F3\ufe0f\u200d\U0001F308"},
		{kind: linkProject, raw: "\U0001F469\u200d", refused: ErrBadProjectLink},
		{kind: linkProject, raw: "\u202eabc", refused: ErrBadProjectLink},
		{kind: linkIssue, raw: "https://git\u200bhub.com/owner/repo/issues/1", refused: ErrBadIssueLink},
		{kind: linkSession, raw: "abc\u200d1", refused: ErrBadSessionLink},
		{kind: linkDrive, raw: "main:Pro\u200bjets", refused: ErrBadDriveLink},
		{kind: "ticket", raw: "x", refused: ErrBadLinkType},
		{kind: linkSession, raw: strings.Repeat("a", mailbox.MaxLinkTargetBytes+1), refused: ErrLinkTooLarge},
	}
	for _, tc := range cases {
		got, err := normalizeTarget(tc.kind, tc.raw)
		if tc.refused != nil {
			if !errors.Is(err, tc.refused) {
				t.Errorf("%s %q error = %v, want %v", tc.kind, tc.raw, err, tc.refused)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s %q = %q, %v, want %q", tc.kind, tc.raw, got, err, tc.want)
		}
	}
}
