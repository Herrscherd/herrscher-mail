package imap

import (
	"io"
	"strconv"
	"strings"
)

const (
	literalKeep     = 4 << 20
	partKeep        = 64 << 20
	maxDepth        = 16
	maxValues       = 1 << 20
	maxQuoted       = 64 << 10
	maxNumberDigits = 10
)

type value struct {
	text      string
	list      []value
	isList    bool
	bare      bool
	truncated bool
}

func (v value) isNil() bool {
	return v.bare && strings.EqualFold(v.text, "NIL")
}

func (c *Client) readLine() ([]value, error) {
	return c.readValues(0)
}

func (c *Client) readValues(depth int) ([]value, error) {
	var values []value
	for {
		next, err := c.readByte()
		if err != nil {
			return nil, err
		}
		if next == ' ' {
			continue
		}
		if next == '\r' || next == ')' {
			return values, c.closeList(next, depth)
		}
		item, err := c.readValue(next, depth)
		if err != nil {
			return nil, err
		}
		values = append(values, item)
		c.values++
		if c.values > maxValues {
			return nil, ErrOversized
		}
		if depth == 0 && isStatusLine(values) {
			return c.statusLine(values)
		}
	}
}

func isStatusLine(values []value) bool {
	return len(values) == 2 && !values[0].isList && values[1].bare && isStatusKeyword(values[1].text)
}

func isStatusKeyword(text string) bool {
	switch strings.ToUpper(text) {
	case "OK", "NO", "BAD", "BYE", "PREAUTH":
		return true
	}
	return false
}

func (c *Client) statusLine(values []value) ([]value, error) {
	text, err := c.statusText()
	if err != nil {
		return nil, err
	}
	status := splitStatusCode(text)
	if status.code != "" {
		values = append(values, value{text: status.code})
	}
	return append(values, value{text: status.rest}), nil
}

func (c *Client) statusText() (string, error) {
	var text []byte
	for {
		symbol, err := c.readByte()
		if err != nil {
			return "", err
		}
		if symbol == '\r' {
			break
		}
		if symbol == '\n' {
			return "", ErrMalformed
		}
		if len(text) >= maxQuoted {
			return "", ErrOversized
		}
		text = append(text, symbol)
	}
	newline, err := c.readByte()
	if err != nil {
		return "", err
	}
	if newline != '\n' {
		return "", ErrMalformed
	}
	return string(text), nil
}

type statusParts struct {
	code string
	rest string
}

func splitStatusCode(text string) statusParts {
	trimmed := strings.TrimLeft(text, " ")
	if !strings.HasPrefix(trimmed, "[") {
		return statusParts{rest: trimmed}
	}
	end := strings.IndexByte(trimmed, ']')
	if end < 0 {
		return statusParts{rest: trimmed}
	}
	return statusParts{code: trimmed[:end+1], rest: strings.TrimLeft(trimmed[end+1:], " ")}
}

func (c *Client) closeList(terminator byte, depth int) error {
	if terminator == ')' {
		if depth == 0 {
			return ErrMalformed
		}
		return nil
	}
	if depth > 0 {
		return ErrMalformed
	}
	newline, err := c.readByte()
	if err != nil {
		return err
	}
	if newline != '\n' {
		return ErrMalformed
	}
	return nil
}

func (c *Client) readValue(first byte, depth int) (value, error) {
	switch first {
	case '(':
		if depth == maxDepth {
			return value{}, ErrOversized
		}
		inner, err := c.readValues(depth + 1)
		if err != nil {
			return value{}, err
		}
		return value{list: inner, isList: true}, nil
	case '"':
		text, err := c.readQuoted()
		if err != nil {
			return value{}, err
		}
		return value{text: text}, nil
	case '{':
		return c.readLiteral()
	default:
		if err := c.reader.UnreadByte(); err != nil {
			return value{}, err
		}
		atom, err := c.readAtom()
		if err != nil {
			return value{}, err
		}
		return value{text: atom, bare: true}, nil
	}
}

func (c *Client) readByte() (byte, error) {
	if c.left <= 0 {
		return 0, ErrOversized
	}
	c.left--
	return c.reader.ReadByte()
}

func (c *Client) readAtom() (string, error) {
	var atom []byte
	for {
		next, err := c.reader.Peek(1)
		if err != nil {
			return "", err
		}
		if strings.IndexByte(" ()\"{\r\n", next[0]) >= 0 {
			break
		}
		symbol, err := c.readByte()
		if err != nil {
			return "", err
		}
		atom = append(atom, symbol)
	}
	if len(atom) == 0 {
		return "", ErrMalformed
	}
	return string(atom), nil
}

func (c *Client) readQuoted() (string, error) {
	var text []byte
	for {
		symbol, err := c.readByte()
		if err != nil {
			return "", err
		}
		switch symbol {
		case '"':
			return string(text), nil
		case '\\':
			escaped, err := c.readByte()
			if err != nil {
				return "", err
			}
			text = append(text, escaped)
		case '\r', '\n':
			return "", ErrMalformed
		default:
			text = append(text, symbol)
		}
		if len(text) > maxQuoted {
			return "", ErrOversized
		}
	}
}

func (c *Client) readLiteral() (value, error) {
	size, err := c.readNumber()
	if err != nil {
		return value{}, err
	}
	if size > c.left {
		return value{}, ErrOversized
	}
	c.left -= size
	keep := min(size, c.literalLimit())
	buf := make([]byte, keep)
	if _, err := io.ReadFull(c.reader, buf); err != nil {
		return value{}, err
	}
	rest := size - keep
	if _, err := io.CopyN(io.Discard, c.reader, int64(rest)); err != nil {
		return value{}, err
	}
	return value{text: string(buf), truncated: rest > 0}, nil
}

func (c *Client) literalLimit() int {
	if c.wide {
		return partKeep
	}
	return literalKeep
}

func (c *Client) readNumber() (int, error) {
	var digits []byte
	for {
		symbol, err := c.readByte()
		if err != nil {
			return 0, err
		}
		if symbol == '}' {
			break
		}
		if symbol < '0' || symbol > '9' || len(digits) >= maxNumberDigits {
			return 0, ErrMalformed
		}
		digits = append(digits, symbol)
	}
	if len(digits) == 0 {
		return 0, ErrMalformed
	}
	number, err := strconv.Atoi(string(digits))
	if err != nil {
		return 0, ErrMalformed
	}
	if err := c.expectCRLF(); err != nil {
		return 0, err
	}
	return number, nil
}

func (c *Client) expectCRLF() error {
	carriage, err := c.readByte()
	if err != nil {
		return err
	}
	newline, err := c.readByte()
	if err != nil {
		return err
	}
	if carriage != '\r' || newline != '\n' {
		return ErrMalformed
	}
	return nil
}
