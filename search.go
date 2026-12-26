package mail

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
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
	searchWindow       = 128
	maxSearchReaders   = 8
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
	folds      *mailbox.FoldTable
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
	return map[string]any{textName: e.name}
}

func searchOperation() contracts.Operation[*account] {
	params := append([]contracts.OperationParam{mailboxParam()}, conditionParams()...)
	params = append(params,
		contracts.OperationParam{Name: paramFolder, Help: "mail.param.search_folder", Role: contracts.ParamValue},
		contracts.OperationParam{Name: paramLimit, Help: "mail.param.limit", Role: contracts.ParamValue},
	)
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationSearch, Help: "mail.op.search", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       params,
		MaxDataBytes: listDataBytes,
	}, searchMessages).WithText(searchText)
}

func searchMessages(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	request, err := parseSearch(call)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	found, err := box.lookup(ctx, request)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return found.output(request), nil
}

type lookupResult struct {
	matched   []mailbox.Message
	places    placement
	truncated bool
}

func (r lookupResult) output(request searchRequest) contracts.OperationOutput {
	hits := make([]searchHit, 0, len(r.matched))
	for index := range r.matched {
		hits = append(hits, searchHit{summary: summarize(r.matched[index], r.places), Excerpt: request.excerpt(r.matched[index])})
	}
	return contracts.OperationOutput{Data: hits, Meta: searchMeta{Truncated: r.truncated, Limit: request.limit}}
}

func (a *account) lookup(ctx context.Context, request searchRequest) (lookupResult, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return lookupResult{}, err
	}
	places, err := lib.layout()
	if err != nil {
		return lookupResult{}, err
	}
	if places.unreadable != nil {
		return lookupResult{}, places.unreadable
	}
	if !places.known(request.folder) {
		return lookupResult{}, ErrUnknownFolder
	}
	matched, err := a.search(ctx, lib, request, places)
	if err != nil {
		return lookupResult{}, err
	}
	truncated := len(matched) > request.limit
	if truncated {
		matched = matched[:request.limit]
	}
	return lookupResult{matched: matched, places: places, truncated: truncated}, nil
}

func valueOf(call contracts.OperationCall, name string) string {
	value, _ := call.Value(name)
	return value
}

func parseSearch(call contracts.OperationCall) (searchRequest, error) {
	request := searchRequest{folder: valueOf(call, paramFolder), folds: mailbox.NewFoldTable()}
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
		return searchRequest{}, ErrEmptySearch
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
		if folded := r.folds.Text(word); folded != "" {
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
	return r.folds.Text(raw), nil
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

type examined struct {
	message mailbox.Message
	matches bool
	err     error
}

func (a *account) search(ctx context.Context, lib *library, request searchRequest, places placement) ([]mailbox.Message, error) {
	matched := make([]mailbox.Message, 0, request.limit+1)
	candidates := slices.DeleteFunc(lib.list(), func(entry mailbox.Message) bool {
		return !places.in(entry, request.folder) || !request.filters(entry)
	})
	readers := request.readers()
	for window := range slices.Chunk(candidates, searchWindow) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		outcomes := a.examineAll(lib, readers, window)
		for index := range outcomes {
			if outcomes[index].err != nil {
				return nil, outcomes[index].err
			}
			if outcomes[index].matches {
				matched = append(matched, outcomes[index].message)
			}
			if len(matched) > request.limit {
				return matched, nil
			}
		}
	}
	return matched, nil
}

func (r *searchRequest) readers() []searchRequest {
	readers := make([]searchRequest, min(runtime.GOMAXPROCS(0), maxSearchReaders))
	for index := range readers {
		readers[index] = *r
		readers[index].folds = r.folds.Fork()
	}
	return readers
}

func (a *account) examineAll(lib *library, readers []searchRequest, window []mailbox.Message) []examined {
	outcomes := make([]examined, len(window))
	var group sync.WaitGroup
	for reader := range readers {
		group.Go(func() {
			for index := reader; index < len(window); index += len(readers) {
				outcomes[index] = a.examine(lib, &readers[reader], window[index])
			}
		})
	}
	group.Wait()
	return outcomes
}

func (a *account) examine(lib *library, request *searchRequest, entry mailbox.Message) examined {
	message, err := lib.load(entry.ID)
	if errors.Is(err, errCorrupt) || errors.Is(err, ErrNoMessage) || (err != nil && a.exclusions.ExcludesMessage(entry)) {
		return examined{}
	}
	if err != nil {
		return examined{err: err}
	}
	if a.exclusions.ExcludesMessage(message) || !request.matches(message) {
		return examined{}
	}
	return examined{message: message, matches: true}
}

func (r *searchRequest) matches(message mailbox.Message) bool {
	return r.filters(message) && r.wordsIn(message)
}

func (r *searchRequest) filters(message mailbox.Message) bool {
	return r.dated(message) && r.flagged(message) && r.correspondents(message)
}

func (r *searchRequest) dated(message mailbox.Message) bool {
	if r.since.set && message.Date.Before(r.since.value) {
		return false
	}
	return !r.until.set || message.Date.Before(r.until.value)
}

func (r *searchRequest) flagged(message mailbox.Message) bool {
	if r.unread.set && message.Unread != r.unread.value {
		return false
	}
	return !r.attachment.set || (len(message.Attachments) > 0) == r.attachment.value
}

func (r *searchRequest) correspondents(message mailbox.Message) bool {
	if r.from != "" && !strings.Contains(r.folds.Text(message.From+" "+message.Sender), r.from) {
		return false
	}
	return r.to == "" || strings.Contains(r.folds.Text(message.To+" "+message.Cc+" "+message.Bcc), r.to)
}

func (r *searchRequest) wordsIn(message mailbox.Message) bool {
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

func (r *searchRequest) corpusOf(message mailbox.Message) string {
	parts := append([]string{message.Subject}, message.Addresses()...)
	parts = append(parts, message.Body)
	for _, attachment := range message.Attachments {
		parts = append(parts, attachment.Name)
	}
	return r.folds.Text(strings.Join(parts, corpusSeparator))
}

func (r *searchRequest) excerpt(message mailbox.Message) string {
	for _, field := range []string{message.Body, message.Subject} {
		if excerpt := r.folds.Excerpt(field, r.terms); excerpt != "" {
			return excerpt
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
		lines = append(lines, view.Text(keySearchTruncated, map[string]any{textLimit: cut.Limit}))
	}
	return strings.Join(lines, "\n"), nil
}
