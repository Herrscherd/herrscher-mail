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
	"strings"
	"time"
	"unicode/utf8"
)

const (
	imapCommandBytes     = 64 << 20
	imapMaxLines         = 1 << 16
	imapHandshakeTimeout = 30 * time.Second
	imapCommandTimeout   = 2 * time.Minute
)

type imapTimeouts struct {
	handshake time.Duration
	command   time.Duration
}

func defaultIMAPTimeouts() imapTimeouts {
	return imapTimeouts{handshake: imapHandshakeTimeout, command: imapCommandTimeout}
}

type imapConn struct {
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

func dialIMAP(ctx context.Context, settings imapSettings) (*imapConn, error) {
	dialer := net.Dialer{Timeout: settings.timeouts.handshake}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(settings.host, settings.port))
	if err != nil {
		return nil, networkError(err)
	}
	session := &imapConn{raw: raw, conn: raw, reader: bufio.NewReader(raw), command: settings.timeouts.command, setup: true}
	session.stop = context.AfterFunc(ctx, func() { closeQuietly(raw) })
	if err := raw.SetDeadline(time.Now().Add(settings.timeouts.handshake)); err != nil {
		session.close()
		return nil, networkError(err)
	}
	if err := session.open(ctx, settings); err != nil {
		session.close()
		return nil, err
	}
	session.setup = false
	return session, nil
}

func networkError(err error) error {
	var keyed interface{ MessageKey() string }
	if err == nil || errors.As(err, &keyed) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrIMAPNetwork, err)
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
		return err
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
		if errors.Is(err, ErrIMAPRefused) {
			return ErrIMAPNoSTARTTLS
		}
		return err
	}
	if c.reader.Buffered() > 0 {
		return ErrIMAPPlaintext
	}
	return nil
}

func (c *imapConn) upgrade(ctx context.Context, settings imapSettings) error {
	tlsConn := tls.Client(c.raw, tlsConfig(settings))
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return networkError(err)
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
	c.values, c.left = 0, imapCommandBytes
	line, err := c.readLine()
	if err != nil {
		return networkError(err)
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
	if !asciiOnly(user) || !asciiOnly(password) {
		return ErrIMAPNonASCII
	}
	_, err := c.run("LOGIN " + quoteIMAP(user) + " " + quoteIMAP(password))
	if errors.Is(err, ErrIMAPRefused) {
		return ErrIMAPLogin
	}
	return err
}

func asciiOnly(text string) bool {
	for index := range len(text) {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func (c *imapConn) logout() {
	if _, err := c.run("LOGOUT"); err != nil {
		return
	}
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
	c.values, c.left = 0, imapCommandBytes
	if err := c.armDeadline(); err != nil {
		return imapReply{}, networkError(err)
	}
	if _, err := io.WriteString(c.conn, tag+" "+command+"\r\n"); err != nil {
		return imapReply{}, networkError(err)
	}
	return c.readReply(tag)
}

func (c *imapConn) armDeadline() error {
	if c.setup {
		return nil
	}
	return c.conn.SetDeadline(time.Now().Add(c.command))
}

func (c *imapConn) readReply(tag string) (imapReply, error) {
	var reply imapReply
	for {
		line, err := c.readLine()
		if err != nil {
			return reply, networkError(err)
		}
		if isTagged(line, tag) {
			return reply, statusError(line)
		}
		if err := reply.add(line); err != nil {
			return reply, err
		}
	}
}

func isTagged(line []imapValue, tag string) bool {
	return len(line) > 0 && line[0].text == tag && !line[0].isList
}

func (r *imapReply) add(line []imapValue) error {
	if len(line) == 0 || line[0].text != "*" {
		return nil
	}
	if len(r.lines) >= imapMaxLines {
		return ErrIMAPOversized
	}
	r.lines = append(r.lines, line)
	return nil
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
