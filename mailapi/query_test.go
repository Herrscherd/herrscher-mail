package mailapi_test

import (
	"errors"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/mailapi"
)

func TestValidateReportsWhatMakesAQueryUnusable(t *testing.T) {
	t.Parallel()
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := map[string]struct {
		change func(*mailapi.MailSearchQuery)
		want   error
	}{
		"complete query":        {change: func(*mailapi.MailSearchQuery) {}},
		"no participant":        {change: func(q *mailapi.MailSearchQuery) { q.Participants = nil }, want: mailapi.ErrMailSearchParticipants},
		"no subject":            {change: func(q *mailapi.MailSearchQuery) { q.Subject = "" }, want: mailapi.ErrMailSearchSubject},
		"window without length": {change: func(q *mailapi.MailSearchQuery) { q.To = q.From }, want: mailapi.ErrMailSearchWindow},
		"limit below one":       {change: func(q *mailapi.MailSearchQuery) { q.Limit = 0 }, want: mailapi.ErrMailSearchLimit},
		"limit above the bound": {change: func(q *mailapi.MailSearchQuery) { q.Limit = mailapi.MaxMailSearchResults + 1 }, want: mailapi.ErrMailSearchLimit},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			query := mailapi.MailSearchQuery{
				Participants: []string{"ana@example.test"},
				Subject:      "point budget",
				From:         from,
				To:           from.Add(time.Hour),
				Limit:        mailapi.MaxMailSearchResults,
			}
			test.change(&query)
			if err := query.Validate(); !errors.Is(err, test.want) {
				t.Errorf("Validate() = %v, want %v", err, test.want)
			}
		})
	}
}
