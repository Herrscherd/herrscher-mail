package mimetext

import (
	"bytes"
	"errors"
	"io"
	"mime"
)

var (
	// ErrPartTooLarge reports a part whose decoded content is above the bound the reader gave.
	ErrPartTooLarge = errors.New("the decoded MIME part is larger than the reader accepts")
	// ErrPartUnreadable reports a part whose header or transfer encoding cannot be read.
	ErrPartUnreadable = errors.New("the MIME part cannot be decoded")
)

// Part is the decoded content of one MIME part, with its media type and the charset its header declares.
type Part struct {
	Type    string
	Charset string
	Data    []byte
}

// DecodePart reads a part from its raw header and its raw body, decodes the body by its transfer encoding, and keeps at most limit bytes.
func DecodePart(rawHeader, rawBody []byte, limit int64) (Part, error) {
	header, _, err := ReadEntity(rawHeader)
	if err != nil {
		return Part{}, ErrPartUnreadable
	}
	charset := ""
	if _, params, parseErr := mime.ParseMediaType(header.Get(headerContentType)); parseErr == nil {
		charset = params["charset"]
	}
	decoded, err := io.ReadAll(io.LimitReader(transferDecoded(header.Get(headerTransfer), bytes.NewReader(rawBody)), limit+1))
	if err != nil {
		return Part{}, ErrPartUnreadable
	}
	if int64(len(decoded)) > limit {
		return Part{}, ErrPartTooLarge
	}
	return Part{Type: MediaType(header), Charset: charset, Data: decoded}, nil
}

// DecodeCharset returns the text of raw in the charset the label names, read as the headers are read.
func DecodeCharset(label string, raw []byte) string {
	return decodeCharset(label, raw)
}
