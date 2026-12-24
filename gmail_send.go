package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"strings"
	"sync/atomic"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	pathMessageSend    = "/messages/send"
	maxSendBytes       = 35 << 20
	keyMessageTooLarge = "mail.error.message_too_large"
)

var (
	errSendRefused = errors.New("gmail refused the message before storing it")
	errSendTooBig  = errors.New("the message is larger than Gmail accepts")
)

type messageTooLargeError struct {
	size  int
	limit int
}

func (e messageTooLargeError) Error() string {
	return fmt.Sprintf("the message weighs %d bytes, above the %d bytes Gmail accepts", e.size, e.limit)
}

func (e messageTooLargeError) MessageKey() string {
	return keyMessageTooLarge
}

func (e messageTooLargeError) MessageParams() map[string]any {
	return map[string]any{"size": e.size, "limit": e.limit}
}

func sendableSize(size int) error {
	if size > maxSendBytes {
		return messageTooLargeError{size: size, limit: maxSendBytes}
	}
	return nil
}

func sendURL(base string) string {
	return strings.Replace(base, "/gmail/v1/", "/upload/gmail/v1/", 1) + pathMessageSend + "?uploadType=multipart"
}

func refuseRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func sendBody(threadID string, raw []byte) (*bytes.Buffer, string, error) {
	metadata := make(map[string]string)
	if threadID != "" {
		metadata["threadId"] = threadID
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, "", err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	metadataPart, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if err != nil {
		return nil, "", err
	}
	if _, err = metadataPart.Write(encoded); err != nil {
		return nil, "", err
	}
	mediaPart, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"message/rfc822"}})
	if err != nil {
		return nil, "", err
	}
	if _, err := mediaPart.Write(raw); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return &body, "multipart/related; boundary=" + writer.Boundary(), nil
}

func (c gmailClient) sendMessage(ctx context.Context, threadID string, raw []byte) error {
	if err := sendableSize(len(raw)); err != nil {
		return errors.Join(errSendRefused, errSendTooBig, err)
	}
	body, contentType, err := sendBody(threadID, raw)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, sendURL(c.base), body)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", contentType)
	client := *c.http
	client.CheckRedirect = refuseRedirects
	response, err := client.Do(request)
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
	case outcomeAmbiguous:
		return err
	}
	return err
}
