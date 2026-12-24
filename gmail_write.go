package mail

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

const (
	gmailModifyScope = "https://www.googleapis.com/auth/gmail.modify"
	pathBatchModify  = "/messages/batchModify"
)

type modifyRequest struct {
	IDs            []string `json:"ids"`
	AddLabelIDs    []string `json:"addLabelIds,omitempty"`
	RemoveLabelIDs []string `json:"removeLabelIds,omitempty"`
}

func (c gmailClient) batchModify(ctx context.Context, request modifyRequest) error {
	return c.write(ctx, pathBatchModify, request, true)
}

func (c gmailClient) write(ctx context.Context, path string, body any, idempotent bool) error {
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

type unknownOutcomeError struct {
	err error
}

func (e *unknownOutcomeError) Error() string {
	return e.err.Error()
}

func (e *unknownOutcomeError) Unwrap() error {
	return e.err
}

func withOutcome(unknown bool, err error) error {
	if unknown {
		return &unknownOutcomeError{err: err}
	}
	return err
}

func definitelyNotApplied(err error) bool {
	if _, unknown := errors.AsType[*unknownOutcomeError](err); unknown {
		return false
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) || isBudgetSpent(err) {
		return true
	}
	refusal, refused := errors.AsType[*apiError](err)
	return refused && refusal.code >= http.StatusBadRequest && refusal.code < http.StatusInternalServerError
}

func (c gmailClient) sendOnce(ctx context.Context, target string, raw []byte) (time.Duration, attemptOutcome, error) {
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

func (c gmailClient) post(ctx context.Context, target, contentType string, body io.Reader) (*http.Response, bool, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, target, body)
	if err != nil {
		return nil, false, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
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
		return 0, outcomeRefused, errors.Join(ErrSignInExpired, &apiError{code: status}, closeErr)
	case status == http.StatusTooManyRequests || (status == http.StatusForbidden && quotaExceeded(raw)):
		return retryAfterOf(response), outcomeThrottled, errors.Join(&apiError{code: status}, closeErr)
	case status == http.StatusForbidden:
		return 0, outcomeRefused, errors.Join(contracts.ErrConnectorForbidden, &apiError{code: status}, closeErr)
	case status >= http.StatusMultipleChoices && status < http.StatusBadRequest:
		return 0, outcomeAmbiguous, errors.Join(&apiError{code: status}, closeErr)
	case status >= http.StatusInternalServerError:
		return 0, outcomeAmbiguous, errors.Join(&apiError{code: status}, closeErr)
	default:
		return 0, outcomeRefused, errors.Join(&apiError{code: status}, closeErr)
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
