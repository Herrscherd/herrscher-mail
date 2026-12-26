package gmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	pathMessageSend = "/messages/send"
	maxSendBytes    = 35 << 20
)

// CheckSize returns a TooLargeError when a message of this size is heavier than Gmail accepts.
func CheckSize(size int) error {
	if size > maxSendBytes {
		return TooLargeError{Size: size, Limit: maxSendBytes}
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

// SendMessage sends a raw message once, in the given thread when there is one.
func (c *Client) SendMessage(ctx context.Context, threadID string, raw []byte) error {
	if err := CheckSize(len(raw)); err != nil {
		return errors.Join(ErrSendRefused, ErrSendTooBig, err)
	}
	body, contentType, err := sendBody(threadID, raw)
	if err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	response, connected, err := c.post(ctx, sendURL(c.base), contentType, body)
	if err != nil && !connected {
		return errors.Join(contracts.ErrConnectorUnsent, ErrUnreachable)
	}
	if err != nil {
		return ErrUnreachable
	}
	_, outcome, err := writeAnswer(response)
	switch outcome {
	case outcomeDone:
		return nil
	case outcomeRefused, outcomeThrottled:
		return errors.Join(ErrSendRefused, err)
	case outcomeAmbiguous, outcomeUnsent:
		return err
	}
	return err
}
