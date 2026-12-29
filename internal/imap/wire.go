package imap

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
	"strings"
	"time"
	"unicode/utf8"
)

const (
	commandBytes     = 64 << 20
	maxLines         = 1 << 16
	handshakeTimeout = 30 * time.Second
	commandTimeout   = 2 * time.Minute
)

// Timeouts bounds the opening of a connection and each command after it.
type Timeouts struct {
	Handshake time.Duration
	Command   time.Duration
}

// DefaultTimeouts returns the timeouts of a normal mailbox.
func DefaultTimeouts() Timeouts {
	return Timeouts{Handshake: handshakeTimeout, Command: commandTimeout}
}

// Config says which server to reach and how to trust it; Pin replaces the check of the authorities.
type Config struct {
	Host        string
	Port        string
	ImplicitTLS bool
	Pin         *[sha256.Size]byte
	Timeouts    Timeouts
}

// Client is an encrypted connection to an IMAP server, for one goroutine at a time.
type Client struct {
	raw     net.Conn
	conn    net.Conn
	reader  *bufio.Reader
	stop    func() bool
	tag     int
	left    int
	values  int
	command time.Duration
	setup   bool
}

// Dial opens an encrypted connection, and sends nothing private before the encryption.
func Dial(ctx context.Context, config Config) (*Client, error) {
	dialer := net.Dialer{Timeout: config.Timeouts.Handshake}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(config.Host, config.Port))
	if err != nil {
		return nil, networkError(err)
	}
	session := &Client{raw: raw, conn: raw, reader: bufio.NewReader(raw), command: config.Timeouts.Command, setup: true}
	session.stop = context.AfterFunc(ctx, func() { closeQuietly(raw) })
	if err := raw.SetDeadline(time.Now().Add(config.Timeouts.Handshake)); err != nil {
		session.Close()
		return nil, networkError(err)
	}
	if err := session.open(ctx, config); err != nil {
		session.Close()
		return nil, err
	}
	session.setup = false
	return session, nil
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
		return c.greeting()
	}
	if err := c.greeting(); err != nil {
		return err
	}
	if err := c.requireSTARTTLS(); err != nil {
		return err
	}
	return c.upgrade(ctx, config)
}

func (c *Client) requireSTARTTLS() error {
	reply, err := c.run("CAPABILITY")
	if err != nil {
		return err
	}
	for _, line := range reply.lines {
		for _, capability := range line[1:] {
			if strings.EqualFold(capability.text, "STARTTLS") {
				return c.startTLSCommand()
			}
		}
	}
	return ErrNoSTARTTLS
}

func (c *Client) startTLSCommand() error {
	if _, err := c.run("STARTTLS"); err != nil {
		if errors.Is(err, ErrRefused) {
			return ErrNoSTARTTLS
		}
		return err
	}
	if c.reader.Buffered() > 0 {
		return ErrPlaintext
	}
	return nil
}

func (c *Client) upgrade(ctx context.Context, config Config) error {
	tlsConn := tls.Client(c.raw, tlsConfig(config))
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return networkError(err)
	}
	c.conn = tlsConn
	c.reader = bufio.NewReader(tlsConn)
	return nil
}

func tlsConfig(config Config) *tls.Config {
	return &tls.Config{
		ServerName:         config.Host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			return checkPeer(state, config)
		},
	}
}

func checkPeer(state tls.ConnectionState, config Config) error {
	if len(state.PeerCertificates) == 0 {
		return &CertificateError{Seen: "none", Cause: x509.UnknownAuthorityError{}}
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	seen := hex.EncodeToString(sum[:])
	if config.Pin != nil {
		if !bytes.Equal(sum[:], config.Pin[:]) {
			return &CertificateError{Seen: seen, Cause: errPinMismatch}
		}
		return nil
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range state.PeerCertificates[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: config.Host, Intermediates: intermediates})
	if err != nil {
		return &CertificateError{Seen: seen, Cause: err}
	}
	return nil
}

func (c *Client) greeting() error {
	c.values, c.left = 0, commandBytes
	line, err := c.readLine()
	if err != nil {
		return networkError(err)
	}
	if len(line) < 2 || line[0].text != "*" || !isStatusOK(line[1].text) {
		return ErrRefused
	}
	return nil
}

func isStatusOK(text string) bool {
	return strings.EqualFold(text, "OK") || strings.EqualFold(text, "PREAUTH")
}

// Login opens the session, and refuses a user or password that could not be sent safely.
func (c *Client) Login(user, password string) error {
	if strings.ContainsAny(user+password, lineBreaks) {
		return ErrCredential
	}
	if !ASCIIOnly(password) {
		return ErrNonASCII
	}
	_, err := c.run("LOGIN " + quoteIMAP(user) + " " + quoteIMAP(password))
	if errors.Is(err, ErrRefused) {
		return ErrLogin
	}
	return err
}

// ASCIIOnly reports whether text holds only ASCII bytes.
func ASCIIOnly(text string) bool {
	for index := range len(text) {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// Logout says goodbye to the server, whose answer does not matter.
func (c *Client) Logout() {
	if _, err := c.run("LOGOUT"); err != nil {
		return
	}
}

const lineBreaks = "\r\n\x00"

func quoteIMAP(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

type commandReply struct {
	lines [][]value
	final []value
}

func (c *Client) run(command string) (commandReply, error) {
	if strings.ContainsAny(command, lineBreaks) {
		return commandReply{}, ErrLineBreak
	}
	c.tag++
	tag := fmt.Sprintf("T%d", c.tag)
	c.values, c.left = 0, commandBytes
	if err := c.armDeadline(); err != nil {
		return commandReply{}, networkError(err)
	}
	if _, err := io.WriteString(c.conn, tag+" "+command+"\r\n"); err != nil {
		return commandReply{}, &UncertainError{Cause: networkError(err)}
	}
	reply, err := c.readReply(tag)
	if err != nil && !errors.Is(err, ErrRefused) {
		return reply, &UncertainError{Cause: err}
	}
	return reply, err
}

func (c *Client) armDeadline() error {
	if c.setup {
		return nil
	}
	return c.conn.SetDeadline(time.Now().Add(c.command))
}

func (c *Client) readReply(tag string) (commandReply, error) {
	var result commandReply
	for {
		line, err := c.readLine()
		if err != nil {
			return result, networkError(err)
		}
		if isTagged(line, tag) {
			result.final = line
			return result, statusError(line)
		}
		if err := result.add(line); err != nil {
			return result, err
		}
	}
}

func isTagged(line []value, tag string) bool {
	return len(line) > 0 && line[0].text == tag && !line[0].isList
}

func (r *commandReply) add(line []value) error {
	if len(line) == 0 || line[0].text != "*" {
		return nil
	}
	if len(r.lines) >= maxLines {
		return ErrOversized
	}
	r.lines = append(r.lines, line)
	return nil
}

func statusError(line []value) error {
	if len(line) < 2 || !isStatusOK(line[1].text) {
		return ErrRefused
	}
	return nil
}

// Close drops the connection.
func (c *Client) Close() {
	c.stop()
	closeQuietly(c.raw)
}
