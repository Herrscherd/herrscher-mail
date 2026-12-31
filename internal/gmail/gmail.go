package gmail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
)

const (
	pageSize         = 100
	maxResponseBytes = 8 << 20
	maxAttempts      = 4
	maxBackoff       = 30 * time.Second
	paramMaxResults  = "maxResults"
	paramFormat      = "format"
)

// Client calls the Gmail API of one mailbox with one access token.
type Client struct {
	base          string
	http          *http.Client
	authorization func() string
	backoff       time.Duration
	budget        *budget
}

type budget struct {
	left int
}

func (b *budget) spend() error {
	if b == nil {
		return nil
	}
	if b.left == 0 {
		return ErrBudgetSpent
	}
	b.left--
	return nil
}

// New returns a client without a request budget.
func New(base string, client *http.Client, token string, backoff time.Duration) *Client {
	authorization := func() string { return "Bearer " + token }
	return &Client{base: base, http: client, authorization: authorization, backoff: backoff}
}

// WithBudget returns a copy of the client that sends at most the given number of requests.
func (c *Client) WithBudget(requests int) *Client {
	bounded := *c
	bounded.budget = &budget{left: requests}
	return &bounded
}

// Covers reports whether the budget still allows the given number of requests.
func (c *Client) Covers(requests int) bool {
	return c.budget == nil || c.budget.left >= requests
}

// Profile is the address of the mailbox and its current history identifier.
type Profile struct {
	HistoryID    string `json:"historyId"`
	EmailAddress string `json:"emailAddress"`
}

// IDPage is one page of message identifiers, with the token of the next one.
type IDPage struct {
	IDs  []string
	Next string
}

// ChangeKind tells what happened to a message in the history.
type ChangeKind int

const (
	// ChangeAdded is a message that entered the mailbox.
	ChangeAdded ChangeKind = iota
	// ChangeDeleted is a message that left the mailbox for good.
	ChangeDeleted
	// ChangeRelabeled is a message whose labels changed.
	ChangeRelabeled
)

// Change is one event of the history, with the labels a relabeled message now carries.
type Change struct {
	Kind     ChangeKind
	ID       string
	LabelIDs []string
}

// HistoryPage is one page of changes, with the token of the next one and the identifier the history has reached.
type HistoryPage struct {
	Changes   []Change
	Next      string
	HistoryID string
}

// Metadata is a message read without its body.
type Metadata struct {
	raw rawMessage
}

// ID returns the identifier of the message.
func (m Metadata) ID() string {
	return m.raw.ID
}

// Addresses returns the headers naming the senders and the recipients.
func (m Metadata) Addresses() []string {
	return m.raw.addresses()
}

// Message returns the message as far as its metadata tells it.
func (m Metadata) Message() mailbox.Message {
	return m.raw.message()
}

// Labels returns the labels of the mailbox.
func (c *Client) Labels(ctx context.Context) ([]mailbox.Label, error) {
	var answer struct {
		Labels []mailbox.Label `json:"labels"`
	}
	if err := c.get(ctx, "/labels", nil, &answer); err != nil {
		return nil, err
	}
	return answer.Labels, nil
}

// Profile returns the profile of the mailbox.
func (c *Client) Profile(ctx context.Context) (Profile, error) {
	var answer Profile
	err := c.get(ctx, "/profile", nil, &answer)
	return answer, err
}

// MessagePage returns one page of the messages of the mailbox, spam and trash included.
func (c *Client) MessagePage(ctx context.Context, token string) (IDPage, error) {
	query := url.Values{paramMaxResults: {strconv.Itoa(pageSize)}, "includeSpamTrash": {"true"}}
	if token != "" {
		query.Set("pageToken", token)
	}
	var page idPage
	if err := c.get(ctx, "/messages", query, &page); err != nil {
		return IDPage{}, err
	}
	return IDPage{IDs: page.identifiers(), Next: page.NextPageToken}, nil
}

// History returns one page of the changes made since the given history identifier.
func (c *Client) History(ctx context.Context, startHistoryID, token string) (HistoryPage, error) {
	query := url.Values{"startHistoryId": {startHistoryID}, "historyTypes": historyKinds(), paramMaxResults: {strconv.Itoa(pageSize)}}
	if token != "" {
		query.Set("pageToken", token)
	}
	var page historyPage
	if err := c.get(ctx, "/history", query, &page); err != nil {
		return HistoryPage{}, err
	}
	return HistoryPage{Changes: page.changes(), Next: page.NextPageToken, HistoryID: page.HistoryID}, nil
}

// Metadata reads the headers of a message without its body.
func (c *Client) Metadata(ctx context.Context, identifier string) (Metadata, error) {
	query := url.Values{paramFormat: {"metadata"}}
	for _, name := range metadataHeaders() {
		query.Add("metadataHeaders", name)
	}
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, query, &message)
	return Metadata{raw: message}, err
}

// MessageLabels returns the label identifiers of a message.
func (c *Client) MessageLabels(ctx context.Context, identifier string) ([]string, error) {
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, url.Values{paramFormat: {"minimal"}}, &message)
	return message.LabelIDs, err
}

// Full reads a whole message, its attachments described but not downloaded.
func (c *Client) Full(ctx context.Context, identifier string) (mailbox.Message, error) {
	var message rawMessage
	err := c.get(ctx, "/messages/"+identifier, url.Values{paramFormat: {"full"}}, &message)
	if err != nil {
		return mailbox.Message{}, err
	}
	return message.message(), nil
}

func (c *Client) get(ctx context.Context, path string, query url.Values, into any) error {
	return c.getWithin(ctx, path, query, into, maxResponseBytes)
}

func (c *Client) getWithin(ctx context.Context, path string, query url.Values, into any, limit int64) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	for attempt := 1; ; attempt++ {
		if err := c.budget.spend(); err != nil {
			return err
		}
		retryAfter, retryable, err := c.once(ctx, target, into, limit)
		if !retryable || attempt == maxAttempts {
			return err
		}
		if err := pause(ctx, c.delay(attempt, retryAfter)); err != nil {
			return err
		}
	}
}

func (c *Client) once(ctx context.Context, target string, into any, limit int64) (time.Duration, bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return 0, false, err
	}
	request.Header.Set("Authorization", c.authorization())
	response, err := c.http.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, false, ctxErr
		}
		return 0, false, ErrUnreachable
	}
	retryAfter, retryable, err := answer(response, into, limit)
	return retryAfter, retryable, errors.Join(err, response.Body.Close())
}

func answer(response *http.Response, into any, limit int64) (time.Duration, bool, error) {
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return 0, false, ErrSignInExpired
	case response.StatusCode == http.StatusForbidden:
		return forbidden(response)
	case response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError:
		return retryAfterOf(response), true, StatusError{Code: response.StatusCode}
	case response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices:
		return 0, false, StatusError{Code: response.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return 0, false, err
	}
	if int64(len(raw)) > limit {
		return 0, false, ErrResponseTooLarge
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return 0, false, ErrUnreadableAnswer
	}
	return 0, false, nil
}

func forbidden(response *http.Response) (time.Duration, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	refusal := StatusError{Code: response.StatusCode}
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

func (c *Client) delay(attempt int, retryAfter time.Duration) time.Duration {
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

func (p historyPage) changes() []Change {
	var found []Change
	for _, record := range p.History {
		for _, item := range record.MessagesAdded {
			found = append(found, Change{Kind: ChangeAdded, ID: item.Message.ID})
		}
		for _, item := range record.MessagesDeleted {
			found = append(found, Change{Kind: ChangeDeleted, ID: item.Message.ID})
		}
		for _, item := range slices.Concat(record.LabelsAdded, record.LabelsRemoved) {
			found = append(found, Change{Kind: ChangeRelabeled, ID: item.Message.ID, LabelIDs: item.Message.LabelIDs})
		}
	}
	return found
}

func (p idPage) identifiers() []string {
	ids := make([]string, 0, len(p.Messages))
	for _, ref := range p.Messages {
		ids = append(ids, ref.ID)
	}
	return ids
}

func historyKinds() []string {
	return []string{"messageAdded", "messageDeleted", "labelAdded", "labelRemoved"}
}

func metadataHeaders() []string {
	return []string{mimetext.HeaderFrom, mimetext.HeaderSender, mimetext.HeaderReplyTo, mimetext.HeaderTo, mimetext.HeaderCc, mimetext.HeaderBcc, mimetext.HeaderSubject, mimetext.HeaderDate, mimetext.HeaderMessageID, mimetext.HeaderInReplyTo, mimetext.HeaderReferences, mimetext.HeaderAutoSubmitted}
}
