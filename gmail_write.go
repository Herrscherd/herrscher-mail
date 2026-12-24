package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type attemptOutcome int

const (
	outcomeDone attemptOutcome = iota
	outcomeRefused
	outcomeThrottled
	outcomeAmbiguous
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
	for attempt := 1; ; attempt++ {
		retryAfter, outcome, err := c.sendOnce(ctx, c.base+path, raw)
		if outcome == outcomeDone {
			return nil
		}
		retryable := outcome == outcomeThrottled || (outcome == outcomeAmbiguous && idempotent)
		if !retryable || attempt == maxAttempts {
			return err
		}
		if err := pause(ctx, c.delay(attempt, retryAfter)); err != nil {
			return err
		}
	}
}

func (c gmailClient) sendOnce(ctx context.Context, target string, raw []byte) (time.Duration, attemptOutcome, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return 0, outcomeRefused, errors.Join(contracts.ErrConnectorUnsent, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, outcomeAmbiguous, ctxErr
		}
		return 0, outcomeAmbiguous, ErrUnreachable
	}
	return writeAnswer(response)
}

func writeAnswer(response *http.Response) (time.Duration, attemptOutcome, error) {
	_, drainErr := io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	closeErr := errors.Join(drainErr, response.Body.Close())
	status := response.StatusCode
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		return 0, outcomeDone, closeErr
	case status == http.StatusUnauthorized:
		return 0, outcomeRefused, errors.Join(contracts.ErrConnectorUnsent, ErrSignInExpired, closeErr)
	case status == http.StatusTooManyRequests:
		return retryAfterOf(response), outcomeThrottled, errors.Join(contracts.ErrConnectorUnsent, &apiError{code: status}, closeErr)
	case status >= http.StatusInternalServerError:
		return 0, outcomeAmbiguous, errors.Join(&apiError{code: status}, closeErr)
	default:
		return 0, outcomeRefused, errors.Join(contracts.ErrConnectorUnsent, &apiError{code: status}, closeErr)
	}
}
