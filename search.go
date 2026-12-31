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

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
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
	dateLayout         = "2006-01-02"
	searchWindow       = 128
	maxSearchReaders   = 8
	keyBadParam        = "mail.error.bad_param"
	keySearchEmpty     = "mail.search.empty"
	keySearchTruncated = "mail.search.truncated"
	templateMailbox    = "Mailbox"
)

type searchRequest struct {
	folder string
	query  mailbox.Query
	limit  int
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

func searchOperation() connector.Operation[*account] {
	params := append([]connector.OperationParam{mailboxParam()}, conditionParams()...)
	params = append(
		params,
		connector.OperationParam{Name: paramFolder, Help: "mail.param.search_folder", Role: connector.ParamValue},
		connector.OperationParam{Name: paramLimit, Help: "mail.param.limit", Role: connector.ParamValue},
	)
	return connector.NewOperation(connector.OperationSpec{
		Name: operationSearch, Help: "mail.op.search", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       params,
		MaxDataBytes: listDataBytes,
	}, searchMessages).WithText(shownText(searchText))
}

func searchMessages(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	request, err := parseSearch(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	found, err := box.lookup(ctx, request)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return found.output(request), nil
}

type lookupResult struct {
	matched   []mailbox.Message
	places    placement
	truncated bool
}

func (r lookupResult) output(request searchRequest) connector.OperationOutput {
	hits := make([]searchHit, 0, len(r.matched))
	for index := range r.matched {
		hits = append(hits, searchHit{summary: summarize(r.matched[index], r.places), Excerpt: request.query.Excerpt(r.matched[index])})
	}
	return connector.OperationOutput{Data: hits, Meta: searchMeta{Truncated: r.truncated, Limit: request.limit}}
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
	if !places.Known(request.folder) {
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

func valueOf(call connector.OperationCall, name string) string {
	value, _ := call.Value(name)
	return value
}

func parseSearch(call connector.OperationCall) (searchRequest, error) {
	request := searchRequest{folder: valueOf(call, paramFolder)}
	if request.folder == "" {
		request.folder = mailbox.FolderAll
	}
	query, err := mailbox.NewQuery(valueOf(call, paramQuery), valueOf(call, paramFrom), valueOf(call, paramTo))
	if err != nil {
		return searchRequest{}, criterionRefusal(err)
	}
	unread, err := optionalFlag(call, paramUnread)
	if err != nil {
		return searchRequest{}, err
	}
	attachment, err := optionalFlag(call, paramAttachment)
	if err != nil {
		return searchRequest{}, err
	}
	since, err := optionalDate(call, paramSince)
	if err != nil {
		return searchRequest{}, err
	}
	until, err := optionalDate(call, paramUntil)
	if err != nil {
		return searchRequest{}, err
	}
	flagged := query.WithFlags(unread, attachment)
	if query, err = flagged.WithDates(since, until); err != nil {
		return searchRequest{}, criterionRefusal(err)
	}
	limit, err := searchLimit(call)
	if err != nil {
		return searchRequest{}, err
	}
	request.query, request.limit = query, limit
	if !query.Narrowed() {
		return searchRequest{}, ErrEmptySearch
	}
	return request, nil
}

func criterionRefusal(err error) error {
	params := map[mailbox.Criterion]string{
		mailbox.CriterionQuery: paramQuery,
		mailbox.CriterionFrom:  paramFrom,
		mailbox.CriterionTo:    paramTo,
		mailbox.CriterionUntil: paramUntil,
	}
	if refused, ok := errors.AsType[mailbox.CriterionError](err); ok {
		return badParamError{name: params[refused.Criterion]}
	}
	return err
}

func optionalFlag(call connector.OperationCall, name string) (mailbox.Optional[bool], error) {
	raw := valueOf(call, name)
	if raw == "" {
		return mailbox.Optional[bool]{}, nil
	}
	flag, err := strconv.ParseBool(raw)
	if err != nil {
		return mailbox.Optional[bool]{}, badParamError{name: name}
	}
	return mailbox.Optional[bool]{Value: flag, Set: true}, nil
}

func optionalDate(call connector.OperationCall, name string) (mailbox.Optional[time.Time], error) {
	raw := valueOf(call, name)
	if raw == "" {
		return mailbox.Optional[time.Time]{}, nil
	}
	if instant, err := time.Parse(time.RFC3339, raw); err == nil {
		return mailbox.Optional[time.Time]{Value: instant, Set: true}, nil
	}
	day, err := time.ParseInLocation(dateLayout, raw, time.UTC)
	if err != nil {
		return mailbox.Optional[time.Time]{}, badParamError{name: name}
	}
	return mailbox.Optional[time.Time]{Value: day, Set: true}, nil
}

func searchLimit(call connector.OperationCall) (int, error) {
	limit, err := limitOr(call, defaultSearchLimit)
	if err != nil {
		return 0, err
	}
	if limit > ListMessages {
		return 0, badParamError{name: paramLimit}
	}
	return limit, nil
}

func limitOr(call connector.OperationCall, fallback int) (int, error) {
	raw := valueOf(call, paramLimit)
	if raw == "" {
		return fallback, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 {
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
	candidates := slices.DeleteFunc(lib.List(), func(entry mailbox.Message) bool {
		return !places.In(entry, request.folder) || !request.query.Filters(entry)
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
		readers[index].query = r.query.Fork()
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
	message, err := lib.Load(entry.ID)
	if errors.Is(err, disk.ErrCorrupt) || errors.Is(err, ErrNoMessage) || (err != nil && a.exclusions.ExcludesMessage(entry)) {
		return examined{}
	}
	if err != nil {
		return examined{err: err}
	}
	if a.exclusions.ExcludesMessage(message) || !request.query.Matches(message) {
		return examined{}
	}
	return examined{message: message, matches: true}
}

func searchText(view connector.TextView) (string, error) {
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
