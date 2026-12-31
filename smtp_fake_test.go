package mail

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

type smtpBehaviour struct {
	password        string
	rejectLogin     bool
	refuseRecipient string
	deferRecipient  string
	cutAfterData    bool
	dataAnswer      string
}

type smtpDelivery struct {
	from       string
	recipients []string
	data       string
}

type fakeSMTP struct {
	listener net.Listener
	cert     tls.Certificate
	leaf     string

	mu          sync.Mutex
	behaviour   smtpBehaviour
	connections int
	dataEnds    int
	deliveries  []smtpDelivery
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	cert := fabricatedCertificate(t)
	sum := sha256.Sum256(cert.Certificate[0])
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeQuietly(listener) })
	fake := &fakeSMTP{
		listener:  listener,
		cert:      cert,
		leaf:      hex.EncodeToString(sum[:]),
		behaviour: smtpBehaviour{password: fakeIMAPPassword},
	}
	go fake.accept()
	return fake
}

func (f *fakeSMTP) port() string {
	_, port, err := net.SplitHostPort(f.listener.Addr().String())
	if err != nil {
		panic(err)
	}
	return port
}

func (f *fakeSMTP) accept() {
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.connections++
		f.mu.Unlock()
		go f.serve(conn)
	}
}

func (f *fakeSMTP) behave(change func(*smtpBehaviour)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.behaviour)
}

func (f *fakeSMTP) current() smtpBehaviour {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.behaviour
}

type smtpCounts struct {
	connections int
	dataEnds    int
}

func (f *fakeSMTP) counts() smtpCounts {
	f.mu.Lock()
	defer f.mu.Unlock()
	return smtpCounts{connections: f.connections, dataEnds: f.dataEnds}
}

func (f *fakeSMTP) sentDeliveries() []smtpDelivery {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]smtpDelivery(nil), f.deliveries...)
}

func (f *fakeSMTP) recordData(from string, recipients []string, body string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dataEnds++
	if f.behaviour.cutAfterData {
		return true
	}
	f.deliveries = append(f.deliveries, smtpDelivery{from: from, recipients: recipients, data: body})
	return false
}

func (f *fakeSMTP) serve(raw net.Conn) {
	defer closeQuietly(raw)
	conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{f.cert}})
	session := &smtpSession{fake: f, conn: conn, reader: bufio.NewReader(conn)}
	if !session.reply("220 fake ready") {
		return
	}
	for {
		line, err := session.reader.ReadString('\n')
		if err != nil {
			return
		}
		if !session.dispatch(strings.TrimRight(line, "\r\n")) {
			return
		}
	}
}

type smtpSession struct {
	fake       *fakeSMTP
	conn       io.ReadWriter
	reader     *bufio.Reader
	from       string
	recipients []string
}

func (s *smtpSession) reply(lines ...string) bool {
	for _, line := range lines {
		if _, err := io.WriteString(s.conn, line+"\r\n"); err != nil {
			return false
		}
	}
	return true
}

func (s *smtpSession) dispatch(line string) bool {
	verb, rest, _ := strings.Cut(line, " ")
	switch strings.ToUpper(verb) {
	case "EHLO":
		return s.reply("250-fake", "250-AUTH PLAIN", "250 OK")
	case "AUTH":
		return s.reply(s.login(rest))
	case "MAIL":
		s.from, s.recipients = envelopeAddress(rest), nil
		return s.reply("250 OK")
	case "RCPT":
		return s.recipient(rest)
	case "DATA":
		return s.data()
	case "RSET":
		s.from, s.recipients = "", nil
		return s.reply("250 OK")
	case "QUIT":
		s.reply("221 bye")
		return false
	}
	return s.reply("500 unknown")
}

func (s *smtpSession) login(argument string) string {
	_, encoded, _ := strings.Cut(argument, " ")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "501 bad token"
	}
	parts := strings.Split(string(decoded), "\x00")
	behaviour := s.fake.current()
	if len(parts) == 3 && parts[2] == behaviour.password && !behaviour.rejectLogin {
		return "235 welcome"
	}
	sent := ""
	if len(parts) == 3 {
		sent = parts[2]
	}
	return "535 the account refused " + sent
}

func (s *smtpSession) recipient(argument string) bool {
	refused := s.fake.current().refuseRecipient
	if refused != "" && strings.Contains(argument, refused) {
		return s.reply("550 no such user")
	}
	deferred := s.fake.current().deferRecipient
	if deferred != "" && strings.Contains(argument, deferred) {
		return s.reply("451 try later")
	}
	s.recipients = append(s.recipients, envelopeAddress(argument))
	return s.reply("250 OK")
}

func (s *smtpSession) data() bool {
	if !s.reply("354 send data") {
		return false
	}
	body, ended := readSMTPData(s.reader)
	if !ended {
		return false
	}
	cut := s.fake.recordData(s.from, s.recipients, body)
	s.from, s.recipients = "", nil
	if cut {
		return false
	}
	return s.reply(s.fake.current().finalAnswer())
}

func (b smtpBehaviour) finalAnswer() string {
	if b.dataAnswer == "" {
		return "250 queued"
	}
	return b.dataAnswer
}

func readSMTPData(reader *bufio.Reader) (string, bool) {
	var body strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", false
		}
		if line == ".\r\n" {
			return body.String(), true
		}
		if _, err := body.WriteString(strings.TrimPrefix(line, ".")); err != nil {
			return "", false
		}
	}
}

func envelopeAddress(argument string) string {
	_, address, _ := strings.Cut(argument, "<")
	address, _, _ = strings.Cut(address, ">")
	return address
}
