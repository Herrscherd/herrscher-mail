package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

const wireSlack = 1 << 10

const (
	base64Group = 3
	base64Block = 4
)

// Content is an attachment as Gmail stores it: its decoded bytes, with the media type and the charset its part declares.
type Content struct {
	Type    string
	Charset string
	Data    []byte
}

// Attachment reads the content of the attachment whose part identifier is part, at most limit bytes, and refuses a larger one before downloading it.
func (c *Client) Attachment(ctx context.Context, identifier, part string, limit int64) (Content, error) {
	var message rawMessage
	if err := c.get(ctx, "/messages/"+identifier, url.Values{paramFormat: {"full"}}, &message); err != nil {
		return Content{}, err
	}
	found, ok := findPart(message.Payload, part)
	if !ok || (found.Body.AttachmentID == "" && found.Body.Data == "") {
		return Content{}, ErrNoPart
	}
	if found.Body.Size > limit {
		return Content{}, AttachmentTooLargeError{Size: found.Body.Size, Limit: limit}
	}
	data, err := c.attachmentData(ctx, identifier, found.Body, limit)
	if err != nil {
		return Content{}, err
	}
	return Content{Type: found.MimeType, Charset: charsetOf(found.Headers), Data: data}, nil
}

func (c *Client) attachmentData(ctx context.Context, identifier string, body partBody, limit int64) ([]byte, error) {
	encoded := body.Data
	if body.AttachmentID != "" {
		var answer struct {
			Data string `json:"data"`
		}
		wire := (limit+base64Group-1)/base64Group*base64Block + wireSlack
		if err := c.getWithin(ctx, "/messages/"+identifier+"/attachments/"+body.AttachmentID, nil, &answer, wire); err != nil {
			if status, found := errors.AsType[StatusError](err); found && status.Code == http.StatusNotFound {
				return nil, ErrNoPart
			}
			return nil, err
		}
		encoded = answer.Data
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return nil, ErrUnreadableAnswer
	}
	if int64(len(data)) > limit {
		return nil, AttachmentTooLargeError{Size: int64(len(data)), Limit: limit}
	}
	return data, nil
}

func findPart(part messagePart, identifier string) (messagePart, bool) {
	if part.PartID == identifier && identifier != "" {
		return part, true
	}
	for index := range part.Parts {
		if found, ok := findPart(part.Parts[index], identifier); ok {
			return found, true
		}
	}
	return messagePart{}, false
}

func charsetOf(headers []header) string {
	for _, item := range headers {
		if !strings.EqualFold(item.Name, "Content-Type") {
			continue
		}
		_, params, err := mime.ParseMediaType(item.Value)
		if err != nil {
			return ""
		}
		return params["charset"]
	}
	return ""
}
