package mail

import (
	"errors"
	"net/http"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
)

func TestTheDefaultClientGivesUpAfterSixtySeconds(t *testing.T) {
	if got := defaultClient().Timeout; got != 60*time.Second {
		t.Fatalf("default client timeout = %v, want 60s", got)
	}
}

func keyOf(err error) string {
	var keyed interface{ MessageKey() string }
	if errors.As(err, &keyed) {
		return keyed.MessageKey()
	}
	return ""
}

type remoteErrorCase struct {
	name           string
	in             error
	wantIs         []error
	wantKey        string
	wantText       string
	wantUnknown    bool
	wantStatus     int
	notApplied     bool
	endsPass       bool
	stopsRules     bool
	unreadable     bool
	outlivesBudget bool
}

func TestRemoteErrorTranslatesEachCaseAndKeepsItsAnswers(t *testing.T) {
	tooLarge := gmail.TooLargeError{Size: 40, Limit: 35}
	cases := []remoteErrorCase{
		{name: "sign-in expired alone", in: gmail.ErrSignInExpired, wantIs: []error{ErrSignInExpired}, wantKey: keySignInExpired, endsPass: true, stopsRules: true},
		{name: "unreachable alone", in: gmail.ErrUnreachable, wantIs: []error{ErrUnreachable}, wantKey: keyUnreachable, wantText: "Gmail could not be reached: try again later"},
		{name: "response too large alone", in: gmail.ErrResponseTooLarge, wantIs: []error{ErrResponseTooLarge}, wantKey: keyTooLarge, unreadable: true},
		{name: "unreadable answer alone", in: gmail.ErrUnreadableAnswer, wantIs: []error{errUnreadableAnswer}, wantKey: keyUnreadableAnswer, unreadable: true},
		{name: "budget spent alone", in: gmail.ErrBudgetSpent, wantIs: []error{gmail.ErrBudgetSpent}, notApplied: true, endsPass: true, stopsRules: true},
		{name: "send refused alone", in: gmail.ErrSendRefused, wantIs: []error{gmail.ErrSendRefused}},
		{name: "send too big alone", in: gmail.ErrSendTooBig, wantIs: []error{gmail.ErrSendTooBig}},
		{
			name:       "connector unsent joined with unreachable",
			in:         errors.Join(contracts.ErrConnectorUnsent, gmail.ErrUnreachable),
			wantIs:     []error{contracts.ErrConnectorUnsent, ErrUnreachable},
			wantKey:    keyUnreachable,
			notApplied: true,
		},
		{
			name:       "sign-in expired joined with 401",
			in:         errors.Join(gmail.ErrSignInExpired, gmail.StatusError{Code: http.StatusUnauthorized}),
			wantIs:     []error{ErrSignInExpired},
			wantKey:    keySignInExpired,
			wantStatus: http.StatusUnauthorized,
			notApplied: true,
			endsPass:   true,
			stopsRules: true,
		},
		{
			name:           "refused joined with too large",
			in:             errors.Join(gmail.ErrSendRefused, gmail.ErrSendTooBig, tooLarge),
			wantIs:         []error{gmail.ErrSendRefused, gmail.ErrSendTooBig},
			wantKey:        keyMessageTooLarge,
			outlivesBudget: true,
		},
		{
			name:           "budget joined with 503 inside unknown outcome",
			in:             gmail.UncertainError{Err: errors.Join(gmail.ErrBudgetSpent, gmail.StatusError{Code: http.StatusServiceUnavailable})},
			wantIs:         []error{gmail.ErrBudgetSpent},
			wantKey:        keyRemoteStatus,
			wantUnknown:    true,
			wantStatus:     http.StatusServiceUnavailable,
			endsPass:       true,
			stopsRules:     true,
			outlivesBudget: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := remoteError(tc.in)
			checkRemoteErrorIdentity(t, tc, got)
			checkRemoteErrorDecisions(t, tc, got)
			if tc.outlivesBudget {
				checkOnlyTheBudgetIsRemoved(t, got)
			}
		})
	}
}

func checkRemoteErrorIdentity(t *testing.T, tc remoteErrorCase, got error) {
	t.Helper()
	for _, want := range tc.wantIs {
		if !errors.Is(got, want) {
			t.Errorf("remoteError = %v, want it to match %v", got, want)
		}
	}
	if keyOf(got) != tc.wantKey {
		t.Errorf("message key = %q, want %q", keyOf(got), tc.wantKey)
	}
	if tc.wantText != "" && got.Error() != tc.wantText {
		t.Errorf("text = %q, want %q", got.Error(), tc.wantText)
	}
	if _, unknown := errors.AsType[*unknownOutcomeError](got); unknown != tc.wantUnknown {
		t.Errorf("unknown outcome = %t, want %t", unknown, tc.wantUnknown)
	}
	code := 0
	if status, found := errors.AsType[*apiError](got); found {
		code = status.code
	}
	if code != tc.wantStatus {
		t.Errorf("status = %d, want %d", code, tc.wantStatus)
	}
}

func checkRemoteErrorDecisions(t *testing.T, tc remoteErrorCase, got error) {
	t.Helper()
	decisions := []struct {
		name string
		got  bool
		want bool
	}{
		{"definitelyNotApplied", definitelyNotApplied(got), tc.notApplied},
		{"endsPass", endsPass(got), tc.endsPass},
		{"stopsRules", stopsRules(t.Context(), got), tc.stopsRules},
		{"isUnreadableAnswer", isUnreadableAnswer(got), tc.unreadable},
	}
	for _, decision := range decisions {
		if decision.got != decision.want {
			t.Errorf("%s = %t, want %t", decision.name, decision.got, decision.want)
		}
	}
}

func checkOnlyTheBudgetIsRemoved(t *testing.T, err error) {
	t.Helper()
	remaining := withoutBudgetSpent(err)
	if remaining == nil {
		t.Fatalf("withoutBudgetSpent(%v) removed everything", err)
	}
	if isBudgetSpent(remaining) {
		t.Errorf("withoutBudgetSpent(%v) still carries the spent budget", err)
	}
}

func TestRemovingTheSpentBudgetKeepsTheOtherRefusals(t *testing.T) {
	refusal := remoteError(errors.Join(gmail.ErrSendRefused, gmail.ErrSendTooBig))
	if remaining := withoutBudgetSpent(refusal); remaining == nil || !errors.Is(remaining, gmail.ErrSendRefused) {
		t.Errorf("withoutBudgetSpent dropped a refusal it does not own: %v", remaining)
	}
}
