package smtp

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeServer struct {
	implicit     bool
	starttls     bool
	authPlain    bool
	password     string
	loginReply   string
	loginCode    string
	refuseSender bool
	refuseRCPT   string
	cutAfterData bool
	smuggle      bool
	dataReply    string
	dataDelay    time.Duration

	cert tls.Certificate
	pin  [sha256.Size]byte

	mu       sync.Mutex
	commands []string
	data     []byte
	port     string
	listener net.Listener
	serving  sync.Once
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	cert := fabricatedCertificate(t)
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	server := &fakeServer{cert: cert, pin: sha256.Sum256(leaf.Raw), password: "hunter2", starttls: true, authPlain: true}
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeQuietly(listener) })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server.port = port
	server.listener = listener
	return server
}

func fabricatedCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func loginCodeOrDefault(code string) string {
	if code == "" {
		return "535"
	}
	return code
}

func (s *fakeServer) config(implicit bool) Config {
	s.serving.Do(func() { go s.accept(s.listener) })
	pin := s.pin
	return Config{Host: "127.0.0.1", Port: s.port, ImplicitTLS: implicit, Pin: &pin, Timeouts: DefaultTimeouts()}
}

func (s *fakeServer) accept(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

type session struct {
	server  *fakeServer
	raw     net.Conn
	conn    net.Conn
	reader  *bufio.Reader
	secured bool
	err     error
}

func (s *fakeServer) serve(raw net.Conn) {
	defer closeQuietly(raw)
	current := &session{server: s, raw: raw, conn: raw, reader: bufio.NewReader(raw), secured: s.implicit}
	if s.implicit {
		current.upgrade()
	}
	current.write("220 fake ready")
	for current.err == nil {
		line, err := current.reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.record(line)
		if current.dispatch(line) {
			return
		}
	}
}

func (c *session) write(line string) {
	if c.err == nil {
		_, c.err = io.WriteString(c.conn, line+"\r\n")
	}
}

func (c *session) upgrade() {
	c.conn = tls.Server(c.raw, &tls.Config{Certificates: []tls.Certificate{c.server.cert}})
	c.reader = bufio.NewReader(c.conn)
}

func (c *session) dispatch(line string) bool {
	verb, rest, _ := strings.Cut(line, " ")
	switch strings.ToUpper(verb) {
	case "EHLO":
		c.hello()
	case "STARTTLS":
		c.startTLS()
		c.secured = true
	case "AUTH":
		c.authenticate(rest)
	case "MAIL":
		c.verdict(c.server.refuseSender, "550 sender refused")
	case "RCPT":
		c.verdict(c.server.refuseRCPT != "" && strings.Contains(rest, c.server.refuseRCPT), "550 no such user")
	case "DATA":
		return c.data()
	case "RSET":
		c.write("250 OK")
	case "QUIT":
		c.write("221 bye")
		return true
	default:
		c.write("500 unknown")
	}
	return false
}

func (c *session) startTLS() {
	reply := "220 go ahead"
	if c.server.smuggle {
		reply += "\r\n250 smuggled"
	}
	c.write(reply)
	c.upgrade()
	c.secured = true
}

func (c *session) hello() {
	c.write("250-fake")
	if c.server.starttls && !c.secured {
		c.write("250-STARTTLS")
	}
	if c.server.authPlain {
		c.write("250-AUTH PLAIN")
	}
	c.write("250 OK")
}

func (c *session) verdict(refused bool, refusal string) {
	if refused {
		c.write(refusal)
		return
	}
	c.write("250 OK")
}

func (c *session) data() bool {
	c.write("354 send data")
	c.server.readData(c.reader)
	if c.server.cutAfterData {
		return true
	}
	time.Sleep(c.server.dataDelay)
	c.write(dataAnswerOrDefault(c.server.dataReply))
	return false
}

func dataAnswerOrDefault(answer string) string {
	if answer == "" {
		return "250 queued"
	}
	return answer
}

func (c *session) authenticate(argument string) {
	_, encoded, _ := strings.Cut(argument, " ")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		c.write("501 bad token")
		return
	}
	parts := strings.Split(string(decoded), "\x00")
	if c.server.loginReply != "" {
		c.write(loginCodeOrDefault(c.server.loginCode) + " " + c.server.loginReply)
		return
	}
	if len(parts) == 3 && parts[2] == c.server.password {
		c.write("235 welcome")
		return
	}
	c.write("535 bad credentials")
}

func (s *fakeServer) readData(reader *bufio.Reader) {
	var data []byte
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if line == ".\r\n" {
			break
		}
		data = append(data, strings.TrimPrefix(line, ".")...)
	}
	s.mu.Lock()
	s.data = data
	s.mu.Unlock()
}

func (s *fakeServer) record(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, line)
}

func (s *fakeServer) sawCommand(prefix string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, command := range s.commands {
		if strings.HasPrefix(strings.ToUpper(command), prefix) {
			return true
		}
	}
	return false
}

func (s *fakeServer) delivered() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data
}
