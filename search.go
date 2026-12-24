package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	operationSearch    = "search"
	paramQuery         = "query"
	paramFrom          = "from"
	paramUnread        = "unread"
	paramAttachment    = "attachment"
	paramSince         = "since"
	paramLimit         = "limit"
	defaultSearchLimit = 50
	maxQueryBytes      = 256
	maxQueryTerms      = 8
	corpusSeparator    = "\x1f"
	dateLayout         = "2006-01-02"
	keyBadParam        = "mail.error.bad_param"
	keySearchEmpty     = "mail.search.empty"
	keySearchTruncated = "mail.search.truncated"
	templateMailbox    = "Mailbox"
)

type optionalValue[T any] struct {
	value T
	set   bool
}

type searchRequest struct {
	folds      *foldTable
	folder     string
	terms      []string
	from       string
	to         string
	unread     optionalValue[bool]
	attachment optionalValue[bool]
	since      optionalValue[time.Time]
	until      optionalValue[time.Time]
	limit      int
}

type searchMeta struct {
	Truncated bool `json:"truncated"`
	Limit     int  `json:"limit"`
}

type searchHit struct {
	summary

	Excerpt string `json:"excerpt"`
}

type badParamError struct {
	name string
}

func (e badParamError) Error() string {
	return "the search parameter " + e.name + " is not valid"
}

func (e badParamError) MessageKey() string {
	return keyBadParam
}

func (e badParamError) MessageParams() map[string]any {
	return map[string]any{"Name": e.name}
}

func searchOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationSearch, Help: "mail.op.search", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params: []contracts.OperationParam{
			mailboxParam(),
			{Name: paramQuery, Help: "mail.param.query", Role: contracts.ParamValue},
			{Name: paramFrom, Help: "mail.param.search_from", Role: contracts.ParamValue},
			choiceParam(paramTo, "mail.param.search_to", false),
			choiceParam(paramUnread, "mail.param.unread", false),
			choiceParam(paramAttachment, "mail.param.attachment", false),
			{Name: paramFolder, Help: "mail.param.search_folder", Role: contracts.ParamValue},
			choiceParam(paramSince, "mail.param.since", false),
			choiceParam(paramUntil, "mail.param.search_until", false),
			{Name: paramLimit, Help: "mail.param.limit", Role: contracts.ParamValue},
		},
		MaxDataBytes: listDataBytes,
	}, searchMessages).WithText(searchText)
}

func searchMessages(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	request, err := parseSearch(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	places, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !places.known(request.folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	matched, err := mailbox.search(request, places)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	truncated := len(matched) > request.limit
	if truncated {
		matched = matched[:request.limit]
	}
	hits := make([]searchHit, 0, len(matched))
	for index := range matched {
		hits = append(hits, searchHit{summary: summarize(matched[index], places), Excerpt: request.excerpt(matched[index])})
	}
	return contracts.OperationOutput{Data: hits, Meta: searchMeta{Truncated: truncated, Limit: request.limit}}, nil
}

func valueOf(call contracts.OperationCall, name string) string {
	value, _ := call.Value(name)
	return value
}

func parseSearch(call contracts.OperationCall) (searchRequest, error) {
	request := searchRequest{folder: valueOf(call, paramFolder), folds: newFoldTable()}
	if request.folder == "" {
		request.folder = folderAll
	}
	if err := request.parseQuery(call); err != nil {
		return searchRequest{}, err
	}
	if err := request.parseFilters(call); err != nil {
		return searchRequest{}, err
	}
	if err := request.parseDates(call); err != nil {
		return searchRequest{}, err
	}
	limit, err := limitOf(call)
	if err != nil {
		return searchRequest{}, err
	}
	request.limit = limit
	if !request.narrowed() {
		return searchRequest{}, badParamError{name: paramQuery}
	}
	return request, nil
}

func (r *searchRequest) parseQuery(call contracts.OperationCall) error {
	terms, err := r.queryTerms(valueOf(call, paramQuery))
	if err != nil {
		return err
	}
	r.terms = terms
	return nil
}

func (r *searchRequest) parseFilters(call contracts.OperationCall) error {
	var err error
	if r.from, err = r.addressFilter(call, paramFrom); err != nil {
		return err
	}
	if r.to, err = r.addressFilter(call, paramTo); err != nil {
		return err
	}
	if r.unread, err = optionalFlag(call, paramUnread); err != nil {
		return err
	}
	r.attachment, err = optionalFlag(call, paramAttachment)
	return err
}

func (r *searchRequest) parseDates(call contracts.OperationCall) error {
	var err error
	if r.since, err = optionalDate(call, paramSince); err != nil {
		return err
	}
	if r.until, err = optionalDate(call, paramUntil); err != nil {
		return err
	}
	if r.since.set && r.until.set && !r.until.value.After(r.since.value) {
		return badParamError{name: paramUntil}
	}
	return nil
}

func (r *searchRequest) narrowed() bool {
	return len(r.terms) > 0 || r.from != "" || r.to != "" || r.unread.set || r.attachment.set || r.since.set || r.until.set
}

func (r *searchRequest) queryTerms(raw string) ([]string, error) {
	if len(raw) > maxQueryBytes {
		return nil, badParamError{name: paramQuery}
	}
	words, closed := splitQuery(raw)
	if !closed {
		return nil, badParamError{name: paramQuery}
	}
	var terms []string
	for _, word := range words {
		if folded := r.folds.text(word); folded != "" {
			terms = append(terms, folded)
		}
	}
	if len(terms) > maxQueryTerms {
		return nil, badParamError{name: paramQuery}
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

func (r *searchRequest) addressFilter(call contracts.OperationCall, name string) (string, error) {
	raw := strings.TrimSpace(valueOf(call, name))
	if len(raw) > maxQueryBytes {
		return "", badParamError{name: name}
	}
	return r.folds.text(raw), nil
}

func optionalFlag(call contracts.OperationCall, name string) (optionalValue[bool], error) {
	raw := valueOf(call, name)
	if raw == "" {
		return optionalValue[bool]{}, nil
	}
	flag, err := strconv.ParseBool(raw)
	if err != nil {
		return optionalValue[bool]{}, badParamError{name: name}
	}
	return optionalValue[bool]{value: flag, set: true}, nil
}

func optionalDate(call contracts.OperationCall, name string) (optionalValue[time.Time], error) {
	raw := valueOf(call, name)
	if raw == "" {
		return optionalValue[time.Time]{}, nil
	}
	if instant, err := time.Parse(time.RFC3339, raw); err == nil {
		return optionalValue[time.Time]{value: instant, set: true}, nil
	}
	day, err := time.ParseInLocation(dateLayout, raw, time.UTC)
	if err != nil {
		return optionalValue[time.Time]{}, badParamError{name: name}
	}
	return optionalValue[time.Time]{value: day, set: true}, nil
}

func limitOf(call contracts.OperationCall) (int, error) {
	raw := valueOf(call, paramLimit)
	if raw == "" {
		return defaultSearchLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > ListMessages {
		return 0, badParamError{name: paramLimit}
	}
	return limit, nil
}

func (a *account) search(request searchRequest, places placement) ([]Message, error) {
	candidates, err := a.candidates(request.folder, places)
	if err != nil {
		return nil, err
	}
	matched := make([]Message, 0)
	for index := range candidates {
		if request.matches(candidates[index]) {
			matched = append(matched, candidates[index])
		}
	}
	return matched, nil
}

func (a *account) candidates(folder string, places placement) ([]Message, error) {
	lib, err := openLibrary(a.root)
	if err != nil {
		return nil, err
	}
	var found []Message
	entries := a.exclusions.keep(lib.list())
	for index := range entries {
		if !places.in(entries[index], folder) {
			continue
		}
		message, err := lib.load(entries[index].ID)
		if errors.Is(err, errCorrupt) || errors.Is(err, ErrNoMessage) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !a.exclusions.excludesMessage(message) {
			found = append(found, message)
		}
	}
	return found, nil
}

func (r *searchRequest) matches(message Message) bool {
	return r.dated(message) && r.flagged(message) && r.correspondents(message) && r.wordsIn(message)
}

func (r *searchRequest) dated(message Message) bool {
	if r.since.set && message.Date.Before(r.since.value) {
		return false
	}
	return !r.until.set || message.Date.Before(r.until.value)
}

func (r *searchRequest) flagged(message Message) bool {
	if r.unread.set && message.Unread != r.unread.value {
		return false
	}
	return !r.attachment.set || (len(message.Attachments) > 0) == r.attachment.value
}

func (r *searchRequest) correspondents(message Message) bool {
	if r.from != "" && !strings.Contains(r.folds.text(message.From+" "+message.Sender), r.from) {
		return false
	}
	return r.to == "" || strings.Contains(r.folds.text(message.To+" "+message.Cc+" "+message.Bcc), r.to)
}

func (r *searchRequest) wordsIn(message Message) bool {
	if len(r.terms) == 0 {
		return true
	}
	corpus := r.corpusOf(message)
	for _, term := range r.terms {
		if !strings.Contains(corpus, term) {
			return false
		}
	}
	return true
}

func (r *searchRequest) corpusOf(message Message) string {
	parts := append([]string{message.Subject}, message.addresses()...)
	parts = append(parts, message.Body)
	for _, attachment := range message.Attachments {
		parts = append(parts, attachment.Name)
	}
	return r.folds.text(strings.Join(parts, corpusSeparator))
}

func (r *searchRequest) excerpt(message Message) string {
	for _, field := range []string{message.Body, message.Subject} {
		if start, found := r.folds.firstMatch(field, r.terms); found {
			return excerptAround(field, start)
		}
	}
	return ""
}

func searchText(view contracts.TextView) (string, error) {
	var hits []searchHit
	if err := json.Unmarshal(view.Data, &hits); err != nil {
		return "", err
	}
	var cut searchMeta
	if len(view.Meta) > 0 {
		if err := json.Unmarshal(view.Meta, &cut); err != nil {
			return "", err
		}
	}
	if len(hits) == 0 {
		return view.Text(keySearchEmpty, map[string]any{templateMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(hits)+1)
	for index := range hits {
		lines = append(lines, summaryLine(&hits[index].summary))
		if hits[index].Excerpt != "" {
			lines = append(lines, "    "+hits[index].Excerpt)
		}
	}
	if cut.Truncated {
		lines = append(lines, view.Text(keySearchTruncated, map[string]any{"Limit": cut.Limit}))
	}
	return strings.Join(lines, "\n"), nil
}
