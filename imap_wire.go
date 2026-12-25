package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	imapDialTimeout     = 30 * time.Second
	imapCommandTimeout  = 2 * time.Minute
	imapCommandBytes    = 64 << 20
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

type imapConn struct {
	raw    net.Conn
	conn   net.Conn
	reader *bufio.Reader
	stop   func() bool
	tag    int
	left   int
	values int
}

func dialIMAP(ctx context.Context, settings imapSettings) (*imapConn, error) {
	dialer := net.Dialer{Timeout: imapDialTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(settings.host, settings.port))
	if err != nil {
		return nil, err
	}
	session := &imapConn{raw: raw, conn: raw, reader: bufio.NewReader(raw)}
	session.stop = context.AfterFunc(ctx, func() { closeQuietly(raw) })
	if err := session.open(ctx, settings); err != nil {
		session.close()
		return nil, err
	}
	return session, nil
}

func closeQuietly(closer io.Closer) {
	if err := closer.Close(); err != nil {
		return
	}
}

func (c *imapConn) open(ctx context.Context, settings imapSettings) error {
	if settings.security == securityTLS {
		if err := c.upgrade(ctx, settings); err != nil {
			return err
		}
		return c.greeting()
	}
	if err := c.greeting(); err != nil {
		return err
	}
	if err := c.requireSTARTTLS(); err != nil {
		return err
	}
	if c.reader.Buffered() > 0 {
		return ErrIMAPPlaintext
	}
	return c.upgrade(ctx, settings)
}

func (c *imapConn) requireSTARTTLS() error {
	reply, err := c.run("CAPABILITY")
	if err != nil {
		return ErrIMAPNoSTARTTLS
	}
	for _, line := range reply.lines {
		for _, value := range line[1:] {
			if strings.EqualFold(value.text, "STARTTLS") {
				return c.startTLSCommand()
			}
		}
	}
	return ErrIMAPNoSTARTTLS
}

func (c *imapConn) startTLSCommand() error {
	if _, err := c.run("STARTTLS"); err != nil {
		return ErrIMAPNoSTARTTLS
	}
	if c.reader.Buffered() > 0 {
		return ErrIMAPPlaintext
	}
	return nil
}

func (c *imapConn) upgrade(ctx context.Context, settings imapSettings) error {
	tlsConn := tls.Client(c.raw, tlsConfig(settings))
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return err
	}
	c.conn = tlsConn
	c.reader = bufio.NewReader(tlsConn)
	return nil
}

func tlsConfig(settings imapSettings) *tls.Config {
	return &tls.Config{
		ServerName:         settings.host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			return checkPeer(state, settings)
		},
	}
}

func checkPeer(state tls.ConnectionState, settings imapSettings) error {
	if len(state.PeerCertificates) == 0 {
		return certificateRefusal("none", x509.UnknownAuthorityError{})
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	seen := hex.EncodeToString(sum[:])
	if settings.pinned {
		if !bytes.Equal(sum[:], settings.pin[:]) {
			return certificateRefusal(seen, errPinMismatch)
		}
		return nil
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range state.PeerCertificates[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: settings.host, Intermediates: intermediates})
	if err != nil {
		return certificateRefusal(seen, err)
	}
	return nil
}

func (c *imapConn) greeting() error {
	c.left = imapCommandBytes
	line, err := c.readLine()
	if err != nil {
		return err
	}
	if len(line) < 2 || line[0].text != "*" || !isStatusOK(line[1].text) {
		return ErrIMAPRefused
	}
	return nil
}

func isStatusOK(text string) bool {
	return strings.EqualFold(text, "OK") || strings.EqualFold(text, "PREAUTH")
}

func (c *imapConn) login(user, password string) error {
	if strings.ContainsAny(user+password, "\r\n\x00") {
		return ErrIMAPSetting
	}
	_, err := c.run("LOGIN " + quoteIMAP(user) + " " + quoteIMAP(password))
	if errors.Is(err, ErrIMAPRefused) {
		return ErrIMAPLogin
	}
	return err
}

func quoteIMAP(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

type imapReply struct {
	lines [][]imapValue
}

func (c *imapConn) run(command string) (imapReply, error) {
	c.tag++
	tag := fmt.Sprintf("T%d", c.tag)
	if err := c.conn.SetDeadline(time.Now().Add(imapCommandTimeout)); err != nil {
		return imapReply{}, err
	}
	if _, err := io.WriteString(c.conn, tag+" "+command+"\r\n"); err != nil {
		return imapReply{}, err
	}
	c.left = imapCommandBytes
	var reply imapReply
	for {
		line, err := c.readLine()
		if err != nil {
			return reply, err
		}
		if len(line) == 0 {
			continue
		}
		if line[0].text == tag && !line[0].isList {
			return reply, statusError(line)
		}
		if line[0].text == "*" {
			reply.lines = append(reply.lines, line)
		}
	}
}

func statusError(line []imapValue) error {
	if len(line) < 2 || !isStatusOK(line[1].text) {
		return ErrIMAPRefused
	}
	return nil
}

func (c *imapConn) close() {
	c.stop()
	closeQuietly(c.raw)
}

func (c *imapConn) readLine() ([]imapValue, error) {
	c.values = 0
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
	}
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
