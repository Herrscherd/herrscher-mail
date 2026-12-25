package mail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultBackoff = time.Second

const (
	gmailAPI         = "https://gmail.googleapis.com/gmail/v1/users/me"
	pageSize         = 100
	maxResponseBytes = 8 << 20
	maxAttempts      = 4
	maxBackoff       = 30 * time.Second
	headerFrom       = "From"
	headerSender     = "Sender"
	headerReplyTo    = "Reply-To"
	headerTo         = "To"
	headerCc         = "Cc"
	headerBcc        = "Bcc"
	headerSubject    = "Subject"
	headerMessageID  = "Message-ID"
	headerInReplyTo  = "In-Reply-To"
	headerReferences = "References"
	headerDate       = "Date"
)

const paramMaxResults = "maxResults"

const paramFormat = "format"

const statusNotFound = http.StatusNotFound

func historyKinds() []string {
	return []string{"messageAdded", "messageDeleted", "labelAdded", "labelRemoved"}
}

func metadataHeaders() []string {
	return []string{headerFrom, headerSender, headerReplyTo, headerTo, headerCc, headerBcc, headerSubject, headerDate, headerMessageID, headerInReplyTo, headerReferences, headerAutoSubmitted}
}

type gmailClient struct {
	base    string
	http    *http.Client
	token   string
	backoff time.Duration
	budget  *requestBudget
}

type requestBudget struct {
	left int
}

func (b *requestBudget) spend() error {
	if b == nil {
		return nil
	}
	if b.left == 0 {
		return errBudgetSpent
	}
	b.left--
	return nil
}

func (b *requestBudget) covers(requests int) bool {
	return b == nil || b.left >= requests
}

type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type messagePart struct {
	PartID   string        `json:"partId"`
	MimeType string        `json:"mimeType"`
	Filename string        `json:"filename"`
	Headers  []header      `json:"headers"`
	Body     partBody      `json:"body"`
	Parts    []messagePart `json:"parts"`
}

type partBody struct {
	Data string `json:"data"`
	Size int64  `json:"size"`
}

type rawMessage struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"threadId"`
	LabelIDs     []string    `json:"labelIds"`
	Snippet      string      `json:"snippet"`
	InternalDate string      `json:"internalDate"`
	Payload      messagePart `json:"payload"`
}

type messageRef struct {
	ID       string   `json:"id"`
	LabelIDs []string `json:"labelIds"`
}

type idPage struct {
	Messages      []messageRef `json:"messages"`
	NextPageToken string       `json:"nextPageToken"`
}

type historyRecord struct {
	MessagesAdded   []historyItem `json:"messagesAdded"`
	MessagesDeleted []historyItem `json:"messagesDeleted"`
	LabelsAdded     []historyItem `json:"labelsAdded"`
	LabelsRemoved   []historyItem `json:"labelsRemoved"`
}

type historyItem struct {
	Message messageRef `json:"message"`
}

type historyPage struct {
	History       []historyRecord `json:"history"`
	NextPageToken string          `json:"nextPageToken"`
	HistoryID     string          `json:"historyId"`
}

func (c gmailClient) labels(ctx context.Context) ([]Label, error) {
	var answer struct {
		Labels []Label `json:"labels"`
	}
	if err := c.get(ctx, "/labels", nil, &answer); err != nil {
		return nil, err
	}
	return answer.Labels, nil
}

type profile struct {
	HistoryID    string `json:"historyId"`
	EmailAddress string `json:"emailAddress"`
}

func (c gmailClient) profile(ctx context.Context) (profile, error) {
	var answer profile
	err := c.get(ctx, "/profile", nil, &answer)
	return answer, err
}

func (c gmailClient) messagePage(ctx context.Context, token string) (idPage, error) {
	query := url.Values{paramMaxResults: {strconv.Itoa(pageSize)}, "includeSpamTrash": {"true"}}
	if token != "" {
		query.Set("pageToken", token)
	}
	var page idPage
	err := c.get(ctx, "/messages", query, &page)
	return page, err
}

func (c gmailClient) history(ctx context.Context, startHistoryID, token string) (historyPage, error) {
	query := url.Values{"startHistoryId": {startHistoryID}, "historyTypes": historyKinds(), paramMaxResults: {strconv.Itoa(pageSize)}}
	if token != "" {
		query.Set("pageToken", token)
	}
	var page historyPage
	err := c.get(ctx, "/history", query, &page)
	return page, err
}

func (c gmailClient) metadata(ctx context.Context, identifier string) (rawMessage, error) {
	query := url.Values{paramFormat: {"metadata"}}
	for _, name := range metadataHeaders() {
		query.Add("metadataHeaders", name)
	}
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, query, &message)
	return message, err
}

func (c gmailClient) minimal(ctx context.Context, identifier string) (rawMessage, error) {
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, url.Values{paramFormat: {"minimal"}}, &message)
	return message, err
}

func (c gmailClient) full(ctx context.Context, identifier string) (rawMessage, error) {
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, url.Values{paramFormat: {"full"}}, &message)
	return message, err
}

func (c gmailClient) get(ctx context.Context, path string, query url.Values, into any) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	for attempt := 1; ; attempt++ {
		if err := c.budget.spend(); err != nil {
			return err
		}
		retryAfter, retryable, err := c.once(ctx, target, into)
		if !retryable || attempt == maxAttempts {
			return err
		}
		if err := pause(ctx, c.delay(attempt, retryAfter)); err != nil {
			return err
		}
	}
}

func (c gmailClient) once(ctx context.Context, target string, into any) (time.Duration, bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return 0, false, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.http.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, false, ctxErr
		}
		return 0, false, ErrUnreachable
	}
	retryAfter, retryable, err := answer(response, into)
	return retryAfter, retryable, errors.Join(err, response.Body.Close())
}

func answer(response *http.Response, into any) (time.Duration, bool, error) {
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return 0, false, ErrSignInExpired
	case response.StatusCode == http.StatusForbidden:
		return forbidden(response)
	case response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError:
		return retryAfterOf(response), true, &apiError{code: response.StatusCode}
	case response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices:
		return 0, false, &apiError{code: response.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return 0, false, err
	}
	if len(raw) > maxResponseBytes {
		return 0, false, ErrResponseTooLarge
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return 0, false, errUnreadableAnswer
	}
	return 0, false, nil
}

func forbidden(response *http.Response) (time.Duration, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	refusal := &apiError{code: response.StatusCode}
	if err == nil && quotaExceeded(raw) {
		return retryAfterOf(response), true, refusal
	}
	return 0, false, refusal
}

func retryAfterOf(response *http.Response) time.Duration {
	seconds, err := strconv.Atoi(response.Header.Get("Retry-After"))
	if err != nil || seconds < 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (c gmailClient) delay(attempt int, retryAfter time.Duration) time.Duration {
	wait := c.backoff << (attempt - 1)
	if retryAfter > wait {
		wait = retryAfter
	}
	return min(wait, maxBackoff)
}

func pause(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (m rawMessage) headerValue(name string) string {
	var values []string
	for _, item := range m.Payload.Headers {
		if strings.EqualFold(item.Name, name) {
			values = append(values, item.Value)
		}
	}
	return strings.Join(values, ", ")
}

func (m rawMessage) addresses() []string {
	return []string{
		m.headerValue(headerFrom), m.headerValue(headerSender), m.headerValue(headerReplyTo),
		m.headerValue(headerTo), m.headerValue(headerCc), m.headerValue(headerBcc),
	}
}

func (m rawMessage) date() time.Time {
	millis, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

func isServerError(err error) bool {
	status, found := errors.AsType[*apiError](err)
	return found && status.code >= http.StatusInternalServerError
}

func isNotFound(err error) bool {
	status, found := errors.AsType[*apiError](err)
	return found && status.code == statusNotFound
}
