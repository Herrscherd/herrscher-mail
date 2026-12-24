package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	pathMessageSend = "/messages/send"
	maxSendBytes    = 5 << 20
)

var (
	errSendRefused = errors.New("Gmail refused the message before storing it")
	errSendTooBig  = errors.New("the message is larger than the Gmail JSON send accepts")
)

func (c gmailClient) sendMessage(ctx context.Context, raw []byte) error {
	if len(raw) > maxSendBytes {
		return errors.Join(errSendRefused, errSendTooBig)
	}
	body, err := json.Marshal(map[string]string{"raw": base64.URLEncoding.EncodeToString(raw)})
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, c.base+pathMessageSend, bytes.NewReader(body))
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		if !connected.Load() {
			return errors.Join(contracts.ErrConnectorUnsent, ErrUnreachable)
		}
		return ErrUnreachable
	}
	_, outcome, err := writeAnswer(response)
	switch outcome {
	case outcomeDone:
		return nil
	case outcomeRefused, outcomeThrottled:
		return errors.Join(errSendRefused, err)
	default:
		return err
	}
}
