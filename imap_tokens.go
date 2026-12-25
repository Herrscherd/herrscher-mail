package mail

import (
	"io"
	"strconv"
	"strings"
)

const (
	imapLiteralKeep     = 4 << 20
	imapMaxDepth        = 16
	imapMaxValues       = 1 << 20
	imapMaxQuoted       = 64 << 10
	imapMaxNumberDigits = 10
)

type imapValue struct {
	text      string
	list      []imapValue
	isList    bool
	bare      bool
	truncated bool
}

func (c *imapConn) readLine() ([]imapValue, error) {
	return c.readValues(0)
}

func (c *imapConn) readValues(depth int) ([]imapValue, error) {
	var values []imapValue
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
		value, err := c.readValue(next, depth)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
		c.values++
		if c.values > imapMaxValues {
			return nil, ErrIMAPOversized
		}
		if depth == 0 && isStatusLine(values) {
			return c.statusLine(values)
		}
	}
}

func isStatusLine(values []imapValue) bool {
	return len(values) == 2 && !values[0].isList && values[1].bare && isStatusKeyword(values[1].text)
}

func isStatusKeyword(text string) bool {
	switch strings.ToUpper(text) {
	case "OK", "NO", "BAD", "BYE", "PREAUTH":
		return true
	}
	return false
}

func (c *imapConn) statusLine(values []imapValue) ([]imapValue, error) {
	text, err := c.statusText()
	if err != nil {
		return nil, err
	}
	status := splitStatusCode(text)
	if status.code != "" {
		values = append(values, imapValue{text: status.code})
	}
	return append(values, imapValue{text: status.rest}), nil
}

func (c *imapConn) statusText() (string, error) {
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
			return "", ErrIMAPMalformed
		}
		if len(text) >= imapMaxQuoted {
			return "", ErrIMAPOversized
		}
		text = append(text, symbol)
	}
	newline, err := c.readByte()
	if err != nil {
		return "", err
	}
	if newline != '\n' {
		return "", ErrIMAPMalformed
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

func (c *imapConn) closeList(terminator byte, depth int) error {
	if terminator == ')' {
		if depth == 0 {
			return ErrIMAPMalformed
		}
		return nil
	}
	if depth > 0 {
		return ErrIMAPMalformed
	}
	newline, err := c.readByte()
	if err != nil {
		return err
	}
	if newline != '\n' {
		return ErrIMAPMalformed
	}
	return nil
}

func (c *imapConn) readValue(first byte, depth int) (imapValue, error) {
	switch first {
	case '(':
		if depth == imapMaxDepth {
			return imapValue{}, ErrIMAPOversized
		}
		inner, err := c.readValues(depth + 1)
		if err != nil {
			return imapValue{}, err
		}
		return imapValue{list: inner, isList: true}, nil
	case '"':
		text, err := c.readQuoted()
		if err != nil {
			return imapValue{}, err
		}
		return imapValue{text: text}, nil
	case '{':
		return c.readLiteral()
	default:
		if err := c.reader.UnreadByte(); err != nil {
			return imapValue{}, err
		}
		atom, err := c.readAtom()
		if err != nil {
			return imapValue{}, err
		}
		return imapValue{text: atom, bare: true}, nil
	}
}

func (c *imapConn) readByte() (byte, error) {
	if c.left <= 0 {
		return 0, ErrIMAPOversized
	}
	c.left--
	return c.reader.ReadByte()
}

func (c *imapConn) readAtom() (string, error) {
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
		return "", ErrIMAPMalformed
	}
	return string(atom), nil
}

func (c *imapConn) readQuoted() (string, error) {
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
			return "", ErrIMAPMalformed
		default:
			text = append(text, symbol)
		}
		if len(text) > imapMaxQuoted {
			return "", ErrIMAPOversized
		}
	}
}

func (c *imapConn) readLiteral() (imapValue, error) {
	size, err := c.readNumber()
	if err != nil {
		return imapValue{}, err
	}
	if size > c.left {
		return imapValue{}, ErrIMAPOversized
	}
	c.left -= size
	keep := min(size, imapLiteralKeep)
	buf := make([]byte, keep)
	if _, err := io.ReadFull(c.reader, buf); err != nil {
		return imapValue{}, err
	}
	rest := size - keep
	if _, err := io.CopyN(io.Discard, c.reader, int64(rest)); err != nil {
		return imapValue{}, err
	}
	return imapValue{text: string(buf), truncated: rest > 0}, nil
}

func (c *imapConn) readNumber() (int, error) {
	var digits []byte
	for {
		symbol, err := c.readByte()
		if err != nil {
			return 0, err
		}
		if symbol == '}' {
			break
		}
		if symbol < '0' || symbol > '9' || len(digits) >= imapMaxNumberDigits {
			return 0, ErrIMAPMalformed
		}
		digits = append(digits, symbol)
	}
	if len(digits) == 0 {
		return 0, ErrIMAPMalformed
	}
	number, err := strconv.Atoi(string(digits))
	if err != nil {
		return 0, ErrIMAPMalformed
	}
	if err := c.expectCRLF(); err != nil {
		return 0, err
	}
	return number, nil
}

func (c *imapConn) expectCRLF() error {
	carriage, err := c.readByte()
	if err != nil {
		return err
	}
	newline, err := c.readByte()
	if err != nil {
		return err
	}
	if carriage != '\r' || newline != '\n' {
		return ErrIMAPMalformed
	}
	return nil
}
