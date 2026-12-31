package mail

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
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"
)

const (
	fakeIMAPUser     = "reader@example.test"
	fakeIMAPPassword = "correct horse battery staple"
	fakeIMAPDate     = "02-Jan-2026 10:00:00 +0000"
)

type fakeIMAPMessage struct {
	uid    uint32
	raw    string
	flags  []string
	modseq uint64
}

type fakeIMAPFolder struct {
	name      string
	attrs     string
	validity  uint32
	messages  []*fakeIMAPMessage
	readOnly  bool
	permanent string
	uidNext   uint32
}

type fakeIMAP struct {
	t        *testing.T
	listener net.Listener
	cert     tls.Certificate
	leaf     string

	mu            sync.Mutex
	implicitTLS   bool
	offerSTARTTLS bool
	injectPlain   bool
	echoPassword  bool
	failSearch    bool
	flagHook      func()
	moveHook      func()
	condstore     bool
	modseq        uint64
	folders       []*fakeIMAPFolder
	commands      []string
	connections   int
	bodyUIDs      []uint32
	plainBodyUIDs []uint32
	headerCut     int
	omitHeader    bool
	noBody        map[uint32]bool
	silentGreet   bool
	silentOn      string
	move          bool
	uidPlus       bool
	copyUIDGone   bool
	copyUIDGoneOf uint32
	copyUIDLie    uint32
	searchHook    func()
	examineHook   func(name string)
	refuseWrites  bool
	refuseVerb    string
	refuseLogin   bool
	dropAfterSend bool
}

func newFakeIMAP(t *testing.T, implicitTLS, offerSTARTTLS bool) *fakeIMAP {
	t.Helper()
	cert := fabricatedCertificate(t)
	sum := sha256.Sum256(cert.Certificate[0])
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeIMAP{t: t, listener: listener, cert: cert, leaf: hex.EncodeToString(sum[:]), implicitTLS: implicitTLS, offerSTARTTLS: offerSTARTTLS}
	t.Cleanup(func() { closeQuietly(listener) })
	go fake.accept()
	return fake
}

func fabricatedCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "imap.fabricated.test"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func (f *fakeIMAP) port() string {
	_, port, err := net.SplitHostPort(f.listener.Addr().String())
	if err != nil {
		f.t.Fatal(err)
	}
	return port
}

func (f *fakeIMAP) accept() {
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

func (f *fakeIMAP) addFolder(name, attrs string) *fakeIMAPFolder {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder := &fakeIMAPFolder{name: name, attrs: attrs, validity: 1}
	f.folders = append(f.folders, folder)
	return folder
}

func (f *fakeIMAP) add(folder *fakeIMAPFolder, raw string, flags ...string) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid := allocUID(folder)
	f.modseq++
	folder.messages = append(folder.messages, &fakeIMAPMessage{uid: uid, raw: raw, flags: flags, modseq: f.modseq})
	return uid
}

func allocUID(folder *fakeIMAPFolder) uint32 {
	folder.uidNext++
	return folder.uidNext
}

func (f *fakeIMAP) remove(folder *fakeIMAPFolder, uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder.messages = slices.DeleteFunc(folder.messages, func(message *fakeIMAPMessage) bool { return message.uid == uid })
}

func (f *fakeIMAP) setFlags(folder *fakeIMAPFolder, uid uint32, flags ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modseq++
	for _, message := range folder.messages {
		if message.uid == uid {
			message.flags = flags
			message.modseq = f.modseq
		}
	}
}

func (f *fakeIMAP) setValidity(folder *fakeIMAPFolder, validity uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder.validity = validity
}

func (f *fakeIMAP) setFailSearch(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failSearch = on
}

func (f *fakeIMAP) setFlagHook(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flagHook = hook
}

func (f *fakeIMAP) setSearchHook(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchHook = hook
}

func (f *fakeIMAP) setExamineHook(hook func(name string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.examineHook = hook
}

func (f *fakeIMAP) runExamineHook(name string) {
	f.mu.Lock()
	hook := f.examineHook
	f.mu.Unlock()
	if hook != nil {
		hook(name)
	}
}

func (f *fakeIMAP) runSearchHook() {
	f.mu.Lock()
	hook := f.searchHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (f *fakeIMAP) setCopyUIDOmitted(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copyUIDGone = on
}

func (f *fakeIMAP) setCopyUIDOmittedFor(uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copyUIDGoneOf = uid
}

func (f *fakeIMAP) setCopyUIDLie(uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copyUIDLie = uid
}

func (f *fakeIMAP) removeFolder(folder *fakeIMAPFolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folders = slices.DeleteFunc(f.folders, func(current *fakeIMAPFolder) bool { return current == folder })
}

func (f *fakeIMAP) setMoveHook(hook func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moveHook = hook
}

func (f *fakeIMAP) runMoveHook() {
	f.mu.Lock()
	hook := f.moveHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (f *fakeIMAP) runFlagHook() {
	f.mu.Lock()
	hook := f.flagHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (f *fakeIMAP) setEchoPassword(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.echoPassword = on
}

func (f *fakeIMAP) setInjectPlain(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.injectPlain = on
}

func (f *fakeIMAP) setCondstore() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.condstore = true
}

func (f *fakeIMAP) dropFolder(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folders = slices.DeleteFunc(f.folders, func(folder *fakeIMAPFolder) bool { return folder.name == name })
}

func (f *fakeIMAP) setModseq(modseq uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modseq = modseq
}

func (f *fakeIMAP) setHeaderCut(limit int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headerCut = limit
}

func (f *fakeIMAP) setOmitHeader(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.omitHeader = on
}

func (f *fakeIMAP) dropBody(uid uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noBody == nil {
		f.noBody = make(map[uint32]bool)
	}
	f.noBody[uid] = true
}

func (f *fakeIMAP) restoreBodies() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noBody = nil
}

func (f *fakeIMAP) setSilentGreeting(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.silentGreet = on
}

func (f *fakeIMAP) setSilentOn(verb string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.silentOn = strings.ToUpper(verb)
}

func (f *fakeIMAP) sent(verb string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, command := range f.commands {
		if strings.HasPrefix(command, verb) {
			count++
		}
	}
	return count
}

func (f *fakeIMAP) connected() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connections
}

func (f *fakeIMAP) lastCommand() string {
	if f == nil {
		return "none (no fake server)"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) == 0 {
		return "none (no command received)"
	}
	return f.commands[len(f.commands)-1]
}

func (f *fakeIMAP) commandsContaining(part string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []string
	for _, command := range f.commands {
		if strings.Contains(command, part) {
			found = append(found, command)
		}
	}
	return found
}

func (f *fakeIMAP) plainBodyFetches() []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.plainBodyUIDs)
}

func (f *fakeIMAP) bodiesFetched() []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.bodyUIDs)
}

func (f *fakeIMAP) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{f.cert}, MinVersion: tls.VersionTLS12}
}

type fakeIMAPSession struct {
	fake     *fakeIMAP
	conn     net.Conn
	reader   *bufio.Reader
	secure   bool
	chosen   *fakeIMAPFolder
	writable bool
}

func (f *fakeIMAP) serve(raw net.Conn) {
	defer closeQuietly(raw)
	conn := raw
	if f.implicitTLS {
		tlsConn := tls.Server(raw, f.tlsConfig())
		if err := tlsConn.HandshakeContext(f.t.Context()); err != nil {
			return
		}
		conn = tlsConn
	}
	s := &fakeIMAPSession{fake: f, conn: conn, reader: bufio.NewReader(conn), secure: f.implicitTLS}
	if !f.silentGreet {
		s.write("* OK fake IMAP ready\r\n")
	}
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			return
		}
		tag, command, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		f.mu.Lock()
		f.commands = append(f.commands, command)
		f.mu.Unlock()
		if s.dispatch(tag, command) {
			return
		}
	}
}

func (s *fakeIMAPSession) write(text string) {
	if _, err := io.WriteString(s.conn, text); err != nil {
		return
	}
}

func (s *fakeIMAPSession) dispatch(tag, command string) bool {
	verb, rest, _ := strings.Cut(command, " ")
	s.fake.mu.Lock()
	silent := s.fake.silentOn != "" && strings.HasPrefix(strings.ToUpper(command), s.fake.silentOn)
	s.fake.mu.Unlock()
	if silent {
		return false
	}
	switch strings.ToUpper(verb) {
	case "CAPABILITY":
		s.capability(tag)
	case "STARTTLS":
		return s.startTLS(tag)
	case "LOGIN":
		s.login(tag, rest)
	case "LIST":
		s.list(tag)
	case "APPEND":
		return s.appendMessage(tag, rest)
	case "EXAMINE":
		s.examine(tag, unquoteIMAP(rest))
	case "SELECT":
		s.selectFolder(tag, unquoteIMAP(rest))
	case "UID":
		return s.uid(tag, rest)
	case "LOGOUT":
		s.write("* BYE bye\r\n" + tag + " OK LOGOUT completed\r\n")
		return true
	default:
		s.write(tag + " BAD unknown command\r\n")
	}
	return false
}

func (s *fakeIMAPSession) capability(tag string) {
	caps := "IMAP4rev1 AUTH=PLAIN"
	if s.fake.condstore {
		caps += " CONDSTORE"
	}
	if s.fake.move {
		caps += " MOVE"
	}
	if s.fake.uidPlus {
		caps += " UIDPLUS"
	}
	if s.fake.offerSTARTTLS && !s.secure {
		caps += " STARTTLS"
	}
	s.write("* CAPABILITY " + caps + "\r\n" + tag + " OK CAPABILITY completed\r\n")
}

func (s *fakeIMAPSession) startTLS(tag string) bool {
	if !s.fake.offerSTARTTLS || s.secure {
		s.write(tag + " BAD no STARTTLS here\r\n")
		return false
	}
	if s.fake.injectPlain {
		s.write(tag + " OK Begin TLS negotiation now\r\n* OK smuggled before the handshake\r\n")
		return true
	}
	s.write(tag + " OK Begin TLS negotiation now\r\n")
	tlsConn := tls.Server(s.conn, s.fake.tlsConfig())
	if err := tlsConn.HandshakeContext(s.fake.t.Context()); err != nil {
		return true
	}
	s.conn = tlsConn
	s.reader = bufio.NewReader(tlsConn)
	s.secure = true
	return false
}

func (s *fakeIMAPSession) login(tag, rest string) {
	parts := strings.SplitN(rest, " ", 2)
	if len(parts) != 2 {
		s.write(tag + " BAD arguments\r\n")
		return
	}
	user, password := unquoteIMAP(parts[0]), unquoteIMAP(parts[1])
	s.fake.mu.Lock()
	refused := s.fake.refuseLogin
	s.fake.mu.Unlock()
	if refused {
		s.write(tag + " NO [AUTHENTICATIONFAILED] refused\r\n")
		return
	}
	if user != fakeIMAPUser || password != fakeIMAPPassword {
		if s.fake.echoPassword {
			s.write(tag + " NO [AUTHENTICATIONFAILED] wrong password " + password + "\r\n")
			return
		}
		s.write(tag + " NO [AUTHENTICATIONFAILED] invalid credentials\r\n")
		return
	}
	s.write(tag + " OK LOGIN completed\r\n")
}

func (s *fakeIMAPSession) list(tag string) {
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	var out strings.Builder
	for _, folder := range s.fake.folders {
		if strings.ContainsAny(folder.name, "\r\n\x00") {
			fmt.Fprintf(&out, "* LIST (%s) \"/\" {%d}\r\n%s\r\n", folder.attrs, len(folder.name), folder.name)
			continue
		}
		fmt.Fprintf(&out, "* LIST (%s) \"/\" \"%s\"\r\n", folder.attrs, folder.name)
	}
	_, _ = out.WriteString(tag + " OK LIST completed\r\n")
	s.write(out.String())
}

func (s *fakeIMAPSession) examine(tag, name string) {
	s.fake.runExamineHook(name)
	folder := s.lookup(name)
	if folder == nil {
		s.write(tag + " NO no such mailbox\r\n")
		return
	}
	s.chosen = folder
	s.writable = false
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	s.write(fmt.Sprintf("* %d EXISTS\r\n* OK [UIDVALIDITY %d] UIDs valid\r\n* OK [HIGHESTMODSEQ %d] highest\r\n* OK [PERMANENTFLAGS (%s)] flags\r\n%s OK [READ-ONLY] EXAMINE completed\r\n",
		len(folder.messages), folder.validity, s.fake.modseq, folder.permanentFlags(), tag))
}

func (s *fakeIMAPSession) lookup(name string) *fakeIMAPFolder {
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	for _, folder := range s.fake.folders {
		if folder.name == name {
			return folder
		}
	}
	return nil
}

func (s *fakeIMAPSession) uid(tag, rest string) bool {
	verb, args, _ := strings.Cut(rest, " ")
	switch strings.ToUpper(verb) {
	case "SEARCH":
		s.search(tag, args)
	case "FETCH":
		s.fetch(tag, args)
	case "STORE", "MOVE", "COPY", "EXPUNGE":
		return s.mutate(tag, strings.ToUpper(verb), args)
	default:
		s.write(tag + " BAD unknown UID command\r\n")
	}
	return false
}

func (s *fakeIMAPSession) search(tag, args string) {
	s.fake.runSearchHook()
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	if s.fake.failSearch {
		s.write(tag + " NO search refused\r\n")
		return
	}
	var out strings.Builder
	_, _ = out.WriteString("* SEARCH")
	for _, message := range s.chosen.messages {
		if !messageMatches(message, args) {
			continue
		}
		fmt.Fprintf(&out, " %d", message.uid)
	}
	_, _ = out.WriteString("\r\n" + tag + " OK SEARCH completed\r\n")
	s.write(out.String())
}

func (s *fakeIMAPSession) fetch(tag, args string) {
	set, items, _ := strings.Cut(args, " ")
	since, changed := parseChangedSince(items)
	if changed {
		s.fake.runFlagHook()
	}
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	if changed && since == 0 {
		s.write(tag + " BAD CHANGEDSINCE 0 is refused\r\n")
		return
	}
	var out strings.Builder
	for index, message := range s.chosen.messages {
		if !inSet(set, message.uid) || (changed && message.modseq <= since) {
			continue
		}
		s.writeRecord(&out, index+1, message, items)
	}
	_, _ = out.WriteString(tag + " OK FETCH completed\r\n")
	s.write(out.String())
}

func (s *fakeIMAPSession) writeRecord(out *strings.Builder, seq int, message *fakeIMAPMessage, items string) {
	fmt.Fprintf(out, "* %d FETCH (UID %d FLAGS (%s)", seq, message.uid, strings.Join(message.flags, " "))
	if strings.Contains(items, "INTERNALDATE") {
		fmt.Fprintf(out, " INTERNALDATE \"%s\" RFC822.SIZE %d", fakeIMAPDate, len(message.raw))
	}
	if strings.Contains(items, "BODY.PEEK[HEADER]") && !s.fake.omitHeader {
		header := cutAt(headerOf(message.raw), s.fake.headerCut)
		fmt.Fprintf(out, " BODY[HEADER]<0> {%d}\r\n%s", len(header), header)
	}
	if strings.Contains(items, "BODY.PEEK[HEADER.FIELDS") && !s.fake.omitHeader {
		header := addressFields(headerOf(message.raw))
		fmt.Fprintf(out, " BODY[HEADER.FIELDS (FROM SENDER REPLY-TO TO CC BCC)]<0> {%d}\r\n%s", len(header), header)
	}
	plain := strings.Contains(items, "BODY[]")
	peek := strings.Contains(items, "BODY.PEEK[]")
	if plain {
		s.fake.plainBodyUIDs = append(s.fake.plainBodyUIDs, message.uid)
	}
	if (plain || peek) && !s.fake.noBody[message.uid] {
		if peek {
			s.fake.bodyUIDs = append(s.fake.bodyUIDs, message.uid)
		}
		body := cutByRequest(message.raw, peekBody.FindStringSubmatch(items))
		fmt.Fprintf(out, " BODY[]<0> {%d}\r\n%s", len(body), body)
	}
	for _, request := range partRequests.FindAllStringSubmatch(items, -1) {
		piece, found := mimePartOf(message.raw, request[1])
		switch {
		case !found:
		case request[2] != "":
			fmt.Fprintf(out, " BODY[%s.MIME]<0> {%d}\r\n%s", request[1], len(piece.header), piece.header)
		default:
			body := cutByRequest(piece.body, request)
			fmt.Fprintf(out, " BODY[%s]<0> {%d}\r\n%s", request[1], len(body), body)
		}
	}
	_, _ = out.WriteString(")\r\n")
}

var (
	partRequests = regexp.MustCompile(`BODY(?:\.PEEK)?\[([0-9.]+)(\.MIME)?\]<0\.(\d+)>`)
	peekBody     = regexp.MustCompile(`BODY\.PEEK\[\]<0\.(\d+)>`)
)

func cutByRequest(text string, request []string) string {
	if len(request) == 0 {
		return text
	}
	limit, err := strconv.Atoi(request[len(request)-1])
	if err != nil || limit >= len(text) {
		return text
	}
	return text[:limit]
}

type rawPart struct {
	header string
	body   string
}

func mimePartOf(raw, part string) (rawPart, bool) {
	head, rest, _ := strings.Cut(raw, "\r\n\r\n")
	mediaType, params, err := mime.ParseMediaType(partHeader(head).Get("Content-Type"))
	if err != nil {
		mediaType = ""
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		if part != "1" {
			return rawPart{}, false
		}
		return rawPart{header: head + "\r\n\r\n", body: rest}, true
	}
	return multipartChild(rest, params["boundary"], part)
}

func partHeader(head string) textproto.MIMEHeader {
	header := textproto.MIMEHeader{}
	for line := range strings.SplitSeq(head, "\r\n") {
		name, value, found := strings.Cut(line, ":")
		if found {
			header.Add(textproto.CanonicalMIMEHeaderKey(name), strings.TrimSpace(value))
		}
	}
	return header
}

func multipartChild(body, boundary, part string) (rawPart, bool) {
	reader := multipart.NewReader(strings.NewReader(body), boundary)
	for index := 1; ; index++ {
		child, err := reader.NextRawPart()
		if err != nil {
			return rawPart{}, false
		}
		if strconv.Itoa(index) != part {
			continue
		}
		content, err := io.ReadAll(child)
		if err != nil {
			return rawPart{}, false
		}
		return rawPart{header: joinedHeader(child.Header) + "\r\n", body: string(content)}, true
	}
}

func joinedHeader(header textproto.MIMEHeader) string {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(header)) {
		for _, value := range header[name] {
			fmt.Fprintf(&out, "%s: %s\r\n", name, value)
		}
	}
	return out.String()
}

func addressFields(header string) string {
	var kept strings.Builder
	keeping := false
	for line := range strings.SplitAfterSeq(header, "\r\n") {
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if keeping {
				_, _ = kept.WriteString(line)
			}
			continue
		}
		name, _, _ := strings.Cut(line, ":")
		keeping = slices.Contains([]string{"from", "sender", "reply-to", "to", "cc", "bcc"}, strings.ToLower(name))
		if keeping {
			_, _ = kept.WriteString(line)
		}
	}
	_, _ = kept.WriteString("\r\n")
	return kept.String()
}

func cutAt(text string, limit int) string {
	if limit <= 0 || limit >= len(text) {
		return text
	}
	return text[:limit]
}

func headerOf(raw string) string {
	header, _, found := strings.Cut(raw, "\r\n\r\n")
	if !found {
		return raw
	}
	return header + "\r\n\r\n"
}

func parseChangedSince(items string) (uint64, bool) {
	_, after, found := strings.Cut(items, "CHANGEDSINCE ")
	if !found {
		return 0, false
	}
	number, _, _ := strings.Cut(after, ")")
	value, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func inSet(set string, uid uint32) bool {
	if set == "1:*" {
		return true
	}
	for _, part := range strings.Split(set, ",") {
		value, err := strconv.ParseUint(part, 10, 32)
		if err == nil && value == uint64(uid) {
			return true
		}
	}
	return false
}

func unquoteIMAP(text string) string {
	text = strings.TrimSpace(text)
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		return strings.ReplaceAll(text[1:len(text)-1], `\"`, `"`)
	}
	return text
}

func imapConfig(t *testing.T, fake *fakeIMAP, security string, extra map[string]string) connector.Config {
	t.Helper()
	settings := map[string]string{
		settingHost:     "127.0.0.1",
		settingPort:     fake.port(),
		settingSecurity: security,
		settingUser:     fakeIMAPUser,
	}
	for key, value := range extra {
		settings[key] = value
	}
	return connector.Config{
		Instance: mustName(t),
		Kind:     kindIMAP,
		Settings: contracts.PluginConfig{Settings: settings},
		Dir:      t.TempDir(),
	}
}

type imapSecrets struct {
	password string
}

func (s imapSecrets) Secret(_ context.Context, key string) (connector.Secret, error) {
	if key != settingPassword {
		return connector.Secret{}, connector.ErrSecretMissing
	}
	return connector.NewSecret(s.password)
}

func (imapSecrets) Replace(context.Context, string, connector.Secret) error {
	return errors.New("the IMAP connector replaces no secret")
}

func closeQuietly(closer io.Closer) {
	if err := closer.Close(); err != nil {
		return
	}
}
