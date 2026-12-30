// Package smtp speaks the send side of SMTP over TLS, within bounds that a hostile server cannot exceed.
package smtp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

const (
	// MaxMessageBytes is the largest message Send accepts.
	MaxMessageBytes  = 25 << 20
	maxReplyLines    = 256
	handshakeTimeout = 30 * time.Second
	commandTimeout   = 2 * time.Minute
	finalTimeout     = 10 * time.Minute
	quitTimeout      = 5 * time.Second
	dataChunkBytes   = 64 << 10
	ehloName         = "[127.0.0.1]"
	lineBreaks       = "\r\n\x00"
	smtpClassOK      = 2
	smtpClassPending = 3
	smtpClassTemp    = 4
	smtpReady        = 220
	smtpFailure      = 400
	smtpPermanent    = 500
	codeLength       = 3
	firstNonASCII    = 0x80
)

// Timeouts bounds the opening of a connection, each command after it, and the final answer to the data.
type Timeouts struct {
	Handshake time.Duration
	Command   time.Duration
	Final     time.Duration
}

// DefaultTimeouts returns the timeouts of a normal mail server, which RFC 5321 gives ten minutes for the final answer.
func DefaultTimeouts() Timeouts {
	return Timeouts{Handshake: handshakeTimeout, Command: commandTimeout, Final: finalTimeout}
}

// Config says which server to reach and how to trust it; Pin replaces the check of the authorities.
type Config struct {
	Host        string
	Port        string
	ImplicitTLS bool
	Pin         *[sha256.Size]byte
	Timeouts    Timeouts
}

// Client is an encrypted connection to an SMTP server, for one goroutine at a time.
type Client struct {
	raw      net.Conn
	conn     net.Conn
	reader   *bufio.Reader
	stop     func() bool
	timeout  time.Duration
	final    time.Duration
	keywords []string
}

type reply struct {
	code  int
	lines []string
}

// Dial opens an encrypted connection, and sends nothing private before the encryption.
func Dial(ctx context.Context, config Config) (*Client, error) {
	dialer := net.Dialer{Timeout: config.Timeouts.Handshake}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(config.Host, config.Port))
	if err != nil {
		return nil, networkError(err)
	}
	client := &Client{raw: raw, conn: raw, reader: bufio.NewReader(raw), timeout: config.Timeouts.Command, final: config.Timeouts.Final}
	client.stop = context.AfterFunc(ctx, func() { closeQuietly(raw) })
	if err := raw.SetDeadline(time.Now().Add(config.Timeouts.Handshake)); err != nil {
		client.Close()
		return nil, networkError(err)
	}
	if err := client.open(ctx, config); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func closeQuietly(closer io.Closer) {
	if err := closer.Close(); err != nil {
		return
	}
}

func (c *Client) open(ctx context.Context, config Config) error {
	if config.ImplicitTLS {
		if err := c.upgrade(ctx, config); err != nil {
			return err
		}
	}
	if _, err := c.greeting(); err != nil {
		return err
	}
	if err := c.hello(); err != nil {
		return err
	}
	if config.ImplicitTLS {
		return nil
	}
	if !c.offers("STARTTLS") {
		return ErrNoSTARTTLS
	}
	if err := c.startTLS(ctx, config); err != nil {
		return err
	}
	return c.hello()
}

func (c *Client) greeting() (reply, error) {
	answer, err := c.readReply()
	if err != nil {
		return reply{}, err
	}
	if answer.code != smtpReady {
		return reply{}, &RefusedError{Code: answer.code, Stage: "greeting"}
	}
	return answer, nil
}

func (c *Client) hello() error {
	answer, err := c.command("EHLO " + ehloName)
	if err != nil {
		return err
	}
	if answer.code/100 != smtpClassOK {
		return &RefusedError{Code: answer.code, Stage: "hello"}
	}
	c.keywords = keywordsOf(answer.lines)
	return nil
}

func keywordsOf(lines []string) []string {
	keywords := make([]string, 0, len(lines))
	for _, line := range lines {
		keywords = append(keywords, strings.ToUpper(line))
	}
	return keywords
}

func (c *Client) offers(keyword string) bool {
	for _, line := range c.keywords {
		if line == keyword || strings.HasPrefix(line, keyword+" ") {
			return true
		}
	}
	return false
}

func (c *Client) startTLS(ctx context.Context, config Config) error {
	answer, err := c.command("STARTTLS")
	if err != nil {
		return err
	}
	if answer.code != smtpReady {
		return &RefusedError{Code: answer.code, Stage: "starttls"}
	}
	if c.reader.Buffered() > 0 {
		return ErrPlaintext
	}
	return c.upgrade(ctx, config)
}

func (c *Client) upgrade(ctx context.Context, config Config) error {
	tlsConn := tls.Client(c.raw, tlsverify.Config(config.Host, config.Pin))
	if err := tlsConn.SetDeadline(time.Now().Add(config.Timeouts.Handshake)); err != nil {
		return networkError(err)
	}
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return networkError(err)
	}
	c.conn = tlsConn
	c.reader = bufio.NewReader(tlsConn)
	return nil
}

// Auth logs in with PLAIN, and refuses a user or password that could not be sent safely.
func (c *Client) Auth(user, password string) error {
	if strings.ContainsAny(user+password, lineBreaks) {
		return ErrCredential
	}
	if !asciiOnly(user) || !asciiOnly(password) {
		return ErrNonASCII
	}
	if !c.offersAuthPlain() {
		return ErrNoAuth
	}
	token := base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + password))
	answer, err := c.command("AUTH PLAIN " + token)
	if err != nil {
		return err
	}
	switch answer.code / 100 {
	case smtpClassOK:
		return nil
	case smtpClassTemp:
		return ErrAuthTemporary
	}
	return ErrLogin
}

func (c *Client) offersAuthPlain() bool {
	for _, line := range c.keywords {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "AUTH" && slices.Contains(fields[1:], "PLAIN") {
			return true
		}
	}
	return false
}

func asciiOnly(text string) bool {
	for index := range len(text) {
		if text[index] >= firstNonASCII {
			return false
		}
	}
	return true
}

// Send hands one message to the server for the sender and the recipients of its envelope, and sends it once.
func (c *Client) Send(sender string, recipients []string, message []byte) error {
	if len(message) > MaxMessageBytes {
		return ErrTooLarge
	}
	if !envelopeAddress(sender) {
		return ErrAddress
	}
	if err := c.expect("MAIL FROM:<"+sender+">", smtpClassOK, "sender"); err != nil {
		return err
	}
	for _, recipient := range recipients {
		if !envelopeAddress(recipient) {
			c.reset()
			return ErrAddress
		}
		if err := c.expect("RCPT TO:<"+recipient+">", smtpClassOK, "recipient"); err != nil {
			c.reset()
			return err
		}
	}
	if err := c.expect("DATA", smtpClassPending, "data"); err != nil {
		c.reset()
		return err
	}
	if err := c.writeData(message); err != nil {
		return err
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.final)); err != nil {
		return &UncertainError{Cause: networkError(err)}
	}
	answer, err := c.readReply()
	if err != nil {
		return &UncertainError{Cause: err}
	}
	switch {
	case answer.code/100 == smtpClassOK:
		return nil
	case answer.code/100 == smtpClassTemp:
		return &RefusedError{Code: answer.code, Stage: "delivery"}
	case answer.code >= smtpPermanent:
		return &RefusedError{Code: answer.code, Stage: "delivery"}
	}
	return &UncertainError{Cause: ErrMalformed}
}

func envelopeAddress(address string) bool {
	return address != "" && !strings.ContainsAny(address, "<> \t"+lineBreaks) && asciiOnly(address)
}

func (c *Client) expect(line string, class int, stage string) error {
	answer, err := c.command(line)
	if err != nil {
		return err
	}
	if answer.code/100 == class {
		return nil
	}
	if answer.code >= smtpFailure {
		return &RefusedError{Code: answer.code, Stage: stage}
	}
	return ErrMalformed
}

func (c *Client) writeData(message []byte) error {
	stuffed := dotStuff(message)
	if len(stuffed) > 0 && stuffed[len(stuffed)-1] != '\n' {
		stuffed = append(stuffed, "\r\n"...)
	}
	stuffed = append(stuffed, ".\r\n"...)
	for start := 0; start < len(stuffed); start += dataChunkBytes {
		end := min(start+dataChunkBytes, len(stuffed))
		if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
			return networkError(err)
		}
		if _, err := c.conn.Write(stuffed[start:end]); err != nil {
			return networkError(err)
		}
	}
	return nil
}

func dotStuff(message []byte) []byte {
	stuffed := make([]byte, 0, len(message)+len(message)/64)
	lineStart := true
	for _, next := range message {
		if lineStart && next == '.' {
			stuffed = append(stuffed, '.')
		}
		stuffed = append(stuffed, next)
		lineStart = next == '\n'
	}
	return stuffed
}

func (c *Client) reset() {
	if _, err := c.command("RSET"); err != nil {
		return
	}
}

func (c *Client) quit() {
	if err := c.conn.SetDeadline(time.Now().Add(quitTimeout)); err != nil {
		return
	}
	if _, err := io.WriteString(c.conn, "QUIT\r\n"); err != nil {
		return
	}
}

// Close says goodbye to an encrypted server for a few seconds at most, then drops the connection.
func (c *Client) Close() {
	c.stop()
	if c.conn != c.raw {
		c.quit()
	}
	closeQuietly(c.raw)
}

func (c *Client) command(line string) (reply, error) {
	if strings.ContainsAny(line, lineBreaks) {
		return reply{}, ErrLineBreak
	}
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return reply{}, networkError(err)
	}
	if _, err := io.WriteString(c.conn, line+"\r\n"); err != nil {
		return reply{}, networkError(err)
	}
	return c.readReply()
}

func (c *Client) readReply() (reply, error) {
	var answer reply
	for {
		line, err := c.readLine()
		if err != nil {
			return reply{}, networkError(err)
		}
		parsed, err := parseLine(line)
		if err != nil {
			return reply{}, err
		}
		if answer.code == 0 {
			answer.code = parsed.code
		}
		if parsed.code != answer.code {
			return reply{}, ErrMalformed
		}
		answer.lines = append(answer.lines, parsed.text)
		if len(answer.lines) > maxReplyLines {
			return reply{}, ErrOversized
		}
		if !parsed.more {
			return answer, nil
		}
	}
}

func (c *Client) readLine() (string, error) {
	line, err := c.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", ErrOversized
	}
	if err != nil {
		return "", err
	}
	return string(bytes.TrimRight(line, "\r\n")), nil
}

type replyLine struct {
	code int
	more bool
	text string
}

func parseLine(line string) (replyLine, error) {
	if len(line) < codeLength {
		return replyLine{}, ErrMalformed
	}
	code, err := strconv.Atoi(line[:codeLength])
	if err != nil || code < 100 {
		return replyLine{}, ErrMalformed
	}
	if len(line) == codeLength {
		return replyLine{code: code}, nil
	}
	switch line[codeLength] {
	case ' ':
		return replyLine{code: code, text: line[codeLength+1:]}, nil
	case '-':
		return replyLine{code: code, more: true, text: line[codeLength+1:]}, nil
	}
	return replyLine{}, ErrMalformed
}

func networkError(err error) error {
	var protocol *protocolError
	var network *NetworkError
	var certificate *tlsverify.CertificateError
	if err == nil || errors.As(err, &protocol) || errors.As(err, &network) || errors.As(err, &certificate) {
		return err
	}
	return &NetworkError{Cause: err}
}
