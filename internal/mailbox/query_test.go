package mailbox

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func criterionOf(err error) Criterion {
	if refused, ok := errors.AsType[CriterionError](err); ok {
		return refused.Criterion
	}
	return ""
}

func TestQueryRefusesEachCriterionByName(t *testing.T) {
	refusals := []struct {
		name, words, from, to string
		criterion             Criterion
	}{
		{"words too long", strings.Repeat("a", maxQueryBytes+1), "", "", CriterionQuery},
		{"too many words", "a b c d e f g h i", "", "", CriterionQuery},
		{"open quote", `"budget`, "", "", CriterionQuery},
		{"sender too long", "", strings.Repeat("a", maxQueryBytes+1), "", CriterionFrom},
		{"recipient too long", "", "", strings.Repeat("a", maxQueryBytes+1), CriterionTo},
	}
	for _, refusal := range refusals {
		_, err := NewQuery(refusal.words, refusal.from, refusal.to)
		if got := criterionOf(err); got != refusal.criterion {
			t.Errorf("%s: refused criterion %q, want %q (error %v)", refusal.name, got, refusal.criterion, err)
		}
	}
}

func TestQueryRefusesTheFirstInvalidCriterionFirst(t *testing.T) {
	long := strings.Repeat("a", maxQueryBytes+1)
	if _, err := NewQuery(long, long, long); criterionOf(err) != CriterionQuery {
		t.Fatalf("error %v, want the words refused first", err)
	}
	if _, err := NewQuery("budget", long, long); criterionOf(err) != CriterionFrom {
		t.Fatalf("error %v, want the sender refused before the recipient", err)
	}
}

func TestQueryIntervalIsHalfOpen(t *testing.T) {
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	query, err := NewQuery("budget", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = query.WithDates(Optional[time.Time]{Value: day, Set: true}, Optional[time.Time]{Value: day, Set: true}); criterionOf(err) != CriterionUntil {
		t.Fatalf("an empty interval: error %v, want the until criterion refused", err)
	}
	narrowed, err := query.WithDates(Optional[time.Time]{Value: day, Set: true}, Optional[time.Time]{Value: day.AddDate(0, 0, 1), Set: true})
	if err != nil {
		t.Fatal(err)
	}
	onStart := Message{Subject: "budget", Date: day}
	onEnd := Message{Subject: "budget", Date: day.AddDate(0, 0, 1)}
	if !narrowed.Matches(onStart) || narrowed.Matches(onEnd) {
		t.Fatal("the interval includes its start and excludes its end")
	}
}

func TestNarrowingAQueryLeavesTheOriginalAlone(t *testing.T) {
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	message := Message{Subject: "budget", Date: day}
	yes := Optional[bool]{Value: true, Set: true}
	narrowings := map[string]func(*Query) (Query, error){
		"unread":     func(query *Query) (Query, error) { return query.WithFlags(yes, Optional[bool]{}), nil },
		"attachment": func(query *Query) (Query, error) { return query.WithFlags(Optional[bool]{}, yes), nil },
		"since": func(query *Query) (Query, error) {
			return query.WithDates(Optional[time.Time]{Value: day.AddDate(0, 0, 1), Set: true}, Optional[time.Time]{})
		},
		"until": func(query *Query) (Query, error) {
			return query.WithDates(Optional[time.Time]{}, Optional[time.Time]{Value: day, Set: true})
		},
	}
	for name, narrow := range narrowings {
		query, err := NewQuery("budget", "", "")
		if err != nil {
			t.Fatal(err)
		}
		narrowed, err := narrow(&query)
		if err != nil {
			t.Fatal(err)
		}
		if narrowed.Matches(message) {
			t.Errorf("%s: the narrowed query lets the message through", name)
		}
		if !query.Matches(message) {
			t.Errorf("%s: the original query refuses the message once narrowed", name)
		}
	}
}

func TestQueryNeedsAWordOrAFilter(t *testing.T) {
	for _, words := range []string{"", `   ""  `} {
		query, err := NewQuery(words, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if query.Narrowed() {
			t.Errorf("words %q alone narrow the search", words)
		}
	}
	query, err := NewQuery("", "ada", "")
	if err != nil {
		t.Fatal(err)
	}
	if !query.Narrowed() {
		t.Fatal("a sender filter alone does not narrow the search")
	}
}

func TestQueryKeepsTheOrderOfAQuotedExpression(t *testing.T) {
	query, err := NewQuery(`"budget projet"`, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !query.Matches(Message{Subject: "Le budget projet 2027"}) {
		t.Fatal("the quoted expression in its order does not match")
	}
	if query.Matches(Message{Subject: "Le projet budget 2027"}) {
		t.Fatal("the quoted expression matches with its words reversed")
	}
}

func TestForkedReadersShareNoFoldTable(t *testing.T) {
	query, err := NewQuery("ÉTÉ", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	for reader := range 8 {
		readers.Go(func() {
			own := query.Fork()
			for index := range 200 {
				subject := fmt.Sprintf("Отчёт %d-%d été", reader, index)
				if !own.Matches(Message{Subject: subject}) {
					t.Errorf("reader %d: %q does not match the word été", reader, subject)
					return
				}
			}
		})
	}
	readers.Wait()
}
