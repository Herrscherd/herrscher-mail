package gmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type attemptOutcome int

const (
	outcomeDone attemptOutcome = iota
	outcomeRefused
	outcomeThrottled
	outcomeAmbiguous
	outcomeUnsent
)

const pathBatchModify = "/messages/batchModify"

// ModifyRequest adds and removes labels on a batch of messages.
type ModifyRequest struct {
	IDs            []string `json:"ids"`
	AddLabelIDs    []string `json:"addLabelIds,omitempty"`
	RemoveLabelIDs []string `json:"removeLabelIds,omitempty"`
}

// BatchModify applies a label change, repeating it when its outcome is unknown.
func (c *Client) BatchModify(ctx context.Context, request ModifyRequest) error {
	return c.write(ctx, pathBatchModify, request, true)
}

func (c *Client) write(ctx context.Context, path string, body any, idempotent bool) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	unknown := false
	var lastErr error
	for attempt := 1; ; attempt++ {
		if spendErr := c.budget.spend(); spendErr != nil {
			return withOutcome(unknown, errors.Join(lastErr, spendErr))
		}
		retryAfter, outcome, err := c.sendOnce(ctx, c.base+path, raw)
		if outcome == outcomeDone {
			return nil
		}
		unknown = unknown || outcome == outcomeAmbiguous
		if outcome == outcomeUnsent && !unknown {
			err = errors.Join(contracts.ErrConnectorUnsent, err)
		}
		if !outcome.retryable(idempotent) || attempt == maxAttempts {
			return withOutcome(unknown, err)
		}
		if pauseErr := pause(ctx, c.delay(attempt, retryAfter)); pauseErr != nil {
			return withOutcome(unknown, errors.Join(err, pauseErr))
		}
		lastErr = err
	}
}

func (o attemptOutcome) retryable(idempotent bool) bool {
	return o == outcomeThrottled || o == outcomeUnsent || (o == outcomeAmbiguous && idempotent)
}

func withOutcome(unknown bool, err error) error {
	if unknown {
		return UncertainError{Err: err}
	}
	return err
}

func (c *Client) sendOnce(ctx context.Context, target string, raw []byte) (time.Duration, attemptOutcome, error) {
	response, connected, err := c.post(ctx, target, "application/json", bytes.NewReader(raw))
	if err == nil {
		return writeAnswer(response)
	}
	outcome := outcomeUnsent
	if connected {
		outcome = outcomeAmbiguous
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return 0, outcome, ctxErr
	}
	return 0, outcome, ErrUnreachable
}

func (c *Client) post(ctx context.Context, target, contentType string, body io.Reader) (*http.Response, bool, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, target, body)
	if err != nil {
		return nil, false, err
	}
	request.Header.Set("Authorization", c.authorization())
	request.Header.Set("Content-Type", contentType)
	client := *c.http
	client.CheckRedirect = refuseRedirects
	response, err := client.Do(request)
	return response, connected.Load(), err
}

func writeAnswer(response *http.Response) (time.Duration, attemptOutcome, error) {
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	closeErr := errors.Join(readErr, response.Body.Close())
	status := response.StatusCode
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		return 0, outcomeDone, closeErr
	case status == http.StatusUnauthorized:
		return 0, outcomeRefused, errors.Join(ErrSignInExpired, StatusError{Code: status}, closeErr)
	case status == http.StatusTooManyRequests || (status == http.StatusForbidden && quotaExceeded(raw)):
		return retryAfterOf(response), outcomeThrottled, errors.Join(StatusError{Code: status}, closeErr)
	case status == http.StatusForbidden:
		return 0, outcomeRefused, errors.Join(contracts.ErrConnectorForbidden, StatusError{Code: status}, closeErr)
	case status >= http.StatusMultipleChoices && status < http.StatusBadRequest:
		return 0, outcomeAmbiguous, errors.Join(StatusError{Code: status}, closeErr)
	case status >= http.StatusInternalServerError:
		return 0, outcomeAmbiguous, errors.Join(StatusError{Code: status}, closeErr)
	default:
		return 0, outcomeRefused, errors.Join(StatusError{Code: status}, closeErr)
	}
}

type gmailFailure struct {
	Error struct {
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
	} `json:"error"`
}

func quotaExceeded(raw []byte) bool {
	var failure gmailFailure
	if json.Unmarshal(raw, &failure) != nil {
		return false
	}
	for _, item := range failure.Error.Errors {
		if isQuotaReason(item.Reason) {
			return true
		}
	}
	return false
}

func isQuotaReason(reason string) bool {
	switch reason {
	case "rateLimitExceeded", "userRateLimitExceeded":
		return true
	}
	return false
}
