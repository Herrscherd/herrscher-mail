package mailbox

import (
	"strings"
	"time"
	"unicode"
)

const (
	maxQueryBytes   = 256
	maxQueryTerms   = 8
	corpusSeparator = "\x1f"
)

// Criterion names a part of a search request.
type Criterion string

// Names of the criteria a refusal can point to.
const (
	CriterionQuery Criterion = "query"
	CriterionFrom  Criterion = "from"
	CriterionTo    Criterion = "to"
	CriterionUntil Criterion = "until"
)

// CriterionError names the search criterion that is not valid.
type CriterionError struct {
	Criterion Criterion
}

func (e CriterionError) Error() string {
	return "the search criterion " + string(e.Criterion) + " is not valid"
}

// Optional is a criterion that the request may leave out.
type Optional[T any] struct {
	Value T
	Set   bool
}

// Query is a checked search request: its words and addresses are folded once, its criteria are typed.
type Query struct {
	folds      *foldTable
	terms      []string
	from       string
	to         string
	unread     Optional[bool]
	attachment Optional[bool]
	since      Optional[time.Time]
	until      Optional[time.Time]
}

// NewQuery checks the words, then the sender and recipient filters, in that order.
func NewQuery(words, sender, recipient string) (Query, error) {
	folds := newFoldTable()
	terms, err := queryTerms(folds, words)
	if err != nil {
		return Query{}, err
	}
	query := Query{folds: folds, terms: terms}
	if query.from, err = addressFilter(folds, sender, CriterionFrom); err != nil {
		return Query{}, err
	}
	if query.to, err = addressFilter(folds, recipient, CriterionTo); err != nil {
		return Query{}, err
	}
	return query, nil
}

// WithFlags returns the query narrowed by its read and attachment flags.
func (q *Query) WithFlags(unread, attachment Optional[bool]) Query {
	narrowed := *q
	narrowed.unread, narrowed.attachment = unread, attachment
	return narrowed
}

// WithDates returns the query narrowed to the half-open interval [since, until), refused when it is empty.
func (q *Query) WithDates(since, until Optional[time.Time]) (Query, error) {
	if since.Set && until.Set && !until.Value.After(since.Value) {
		return Query{}, CriterionError{Criterion: CriterionUntil}
	}
	narrowed := *q
	narrowed.since, narrowed.until = since, until
	return narrowed, nil
}

// Narrowed reports whether the query holds at least one word or one filter.
func (q *Query) Narrowed() bool {
	return len(q.terms) > 0 || q.from != "" || q.to != "" || q.unread.Set || q.attachment.Set || q.since.Set || q.until.Set
}

// Fork returns the query with a fold table of its own, for a reader running beside others.
func (q *Query) Fork() Query {
	forked := *q
	forked.folds = q.folds.fork()
	return forked
}

// Filters reports whether a message passes the date, flag and correspondent criteria, without its words.
func (q *Query) Filters(message Message) bool {
	return q.dated(message) && q.flagged(message) && q.correspondents(message)
}

// Matches reports whether a message passes every criterion, its words included.
func (q *Query) Matches(message Message) bool {
	return q.Filters(message) && q.wordsIn(message)
}

// Excerpt returns the text around the first word found in the body, else in the subject, or the empty string.
func (q *Query) Excerpt(message Message) string {
	for _, field := range []string{message.Body, message.Subject} {
		if excerpt := q.folds.excerpt(field, q.terms); excerpt != "" {
			return excerpt
		}
	}
	return ""
}

func queryTerms(folds *foldTable, raw string) ([]string, error) {
	if len(raw) > maxQueryBytes {
		return nil, CriterionError{Criterion: CriterionQuery}
	}
	words, closed := splitQuery(raw)
	if !closed {
		return nil, CriterionError{Criterion: CriterionQuery}
	}
	var terms []string
	for _, word := range words {
		if folded := folds.text(word); folded != "" {
			terms = append(terms, folded)
		}
	}
	if len(terms) > maxQueryTerms {
		return nil, CriterionError{Criterion: CriterionQuery}
	}
	return terms, nil
}

func splitQuery(raw string) ([]string, bool) {
	var words []string
	var current []rune
	quoted := false
	flush := func() {
		if word := strings.TrimSpace(string(current)); word != "" {
			words = append(words, word)
		}
		current = current[:0]
	}
	for _, character := range raw {
		switch {
		case character == '"':
			flush()
			quoted = !quoted
		case unicode.IsSpace(character) && !quoted:
			flush()
		default:
			current = append(current, character)
		}
	}
	flush()
	return words, !quoted
}

func addressFilter(folds *foldTable, raw string, criterion Criterion) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxQueryBytes {
		return "", CriterionError{Criterion: criterion}
	}
	return folds.text(trimmed), nil
}

func (q *Query) dated(message Message) bool {
	if q.since.Set && message.Date.Before(q.since.Value) {
		return false
	}
	return !q.until.Set || message.Date.Before(q.until.Value)
}

func (q *Query) flagged(message Message) bool {
	if q.unread.Set && message.Unread != q.unread.Value {
		return false
	}
	return !q.attachment.Set || (len(message.Attachments) > 0) == q.attachment.Value
}

func (q *Query) correspondents(message Message) bool {
	if q.from != "" && !strings.Contains(q.folds.text(message.From+" "+message.Sender), q.from) {
		return false
	}
	return q.to == "" || strings.Contains(q.folds.text(message.To+" "+message.Cc+" "+message.Bcc), q.to)
}

func (q *Query) wordsIn(message Message) bool {
	if len(q.terms) == 0 {
		return true
	}
	corpus := q.corpusOf(message)
	for _, term := range q.terms {
		if !strings.Contains(corpus, term) {
			return false
		}
	}
	return true
}

func (q *Query) corpusOf(message Message) string {
	parts := append([]string{message.Subject}, message.Addresses()...)
	parts = append(parts, message.Body)
	for _, attachment := range message.Attachments {
		parts = append(parts, attachment.Name)
	}
	return q.folds.text(strings.Join(parts, corpusSeparator))
}
