package mail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	gmailAPI         = "https://gmail.googleapis.com/gmail/v1/users/me"
	pageSize         = 100
	maxResponseBytes = 8 << 20
	maxAttempts      = 4
	defaultBackoff   = time.Second
	maxBackoff       = 30 * time.Second
	headerFrom       = "From"
	headerSender     = "Sender"
	headerReplyTo    = "Reply-To"
	headerTo         = "To"
	headerCc         = "Cc"
	headerSubject    = "Subject"
	headerDate       = "Date"
)

var (
	// ErrSignInExpired reports an account whose access Gmail refused: the operator signs in again.
	ErrSignInExpired = errors.New("the Gmail sign in of this account expired: sign in again")
	// ErrResponseTooLarge reports a Gmail answer above the size the connector reads.
	ErrResponseTooLarge = errors.New("the answer of Gmail is larger than the connector reads")
)

func metadataHeaders() []string {
	return []string{headerFrom, headerSender, headerReplyTo, headerTo, headerCc, headerSubject, headerDate}
}

type apiError struct {
	code int
}

func (e *apiError) Error() string {
	return "Gmail answered status " + strconv.Itoa(e.code)
}

type gmailClient struct {
	base    string
	http    *http.Client
	token   string
	backoff time.Duration
}

type label struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type messagePart struct {
	MimeType string        `json:"mimeType"`
	Headers  []header      `json:"headers"`
	Body     partBody      `json:"body"`
	Parts    []messagePart `json:"parts"`
}

type partBody struct {
	Data string `json:"data"`
}

type rawMessage struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"threadId"`
	LabelIDs     []string    `json:"labelIds"`
	Snippet      string      `json:"snippet"`
	InternalDate string      `json:"internalDate"`
	Payload      messagePart `json:"payload"`
}

type idPage struct {
	Messages      []idEntry `json:"messages"`
	NextPageToken string    `json:"nextPageToken"`
}

type idEntry struct {
	ID string `json:"id"`
}

func (c gmailClient) labels(ctx context.Context) ([]label, error) {
	var answer struct {
		Labels []label `json:"labels"`
	}
	if err := c.get(ctx, "/labels", nil, &answer); err != nil {
		return nil, err
	}
	return answer.Labels, nil
}

func (c gmailClient) messageIDs(ctx context.Context, limit int) ([]string, error) {
	var ids []string
	pageToken := ""
	for len(ids) < limit {
		query := url.Values{"maxResults": {strconv.Itoa(pageSize)}}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		var page idPage
		if err := c.get(ctx, "/messages", query, &page); err != nil {
			return nil, err
		}
		for _, entry := range page.Messages {
			ids = append(ids, entry.ID)
		}
		if page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (c gmailClient) metadata(ctx context.Context, identifier string) (rawMessage, error) {
	query := url.Values{"format": {"metadata"}}
	for _, name := range metadataHeaders() {
		query.Add("metadataHeaders", name)
	}
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, query, &message)
	return message, err
}

func (c gmailClient) full(ctx context.Context, identifier string) (rawMessage, error) {
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, url.Values{"format": {"full"}}, &message)
	return message, err
}

func (c gmailClient) get(ctx context.Context, path string, query url.Values, into any) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	for attempt := 1; ; attempt++ {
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
		return 0, false, err
	}
	retryAfter, retryable, err := answer(response, into)
	return retryAfter, retryable, errors.Join(err, response.Body.Close())
}

func answer(response *http.Response, into any) (time.Duration, bool, error) {
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return 0, false, ErrSignInExpired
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
	return 0, false, json.Unmarshal(raw, into)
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
		m.headerValue(headerTo), m.headerValue(headerCc),
	}
}

func (m rawMessage) date() time.Time {
	millis, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

func (m rawMessage) plainText() string {
	return plainTextOf(m.Payload)
}

func plainTextOf(part messagePart) string {
	if part.MimeType == "text/plain" && part.Body.Data != "" {
		return decodeBody(part.Body.Data)
	}
	for _, child := range part.Parts {
		if text := plainTextOf(child); text != "" {
			return text
		}
	}
	return ""
}

func decodeBody(data string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(data, "="))
	if err != nil {
		return ""
	}
	return string(decoded)
}
