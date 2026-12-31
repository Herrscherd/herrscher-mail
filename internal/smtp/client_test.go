package smtp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

func sendTo(t *testing.T, server *fakeServer, implicit bool, recipients []string, message []byte) error {
	t.Helper()
	client, err := Dial(context.Background(), server.config(implicit))
	if err != nil {
		return err
	}
	defer client.Close()
	if err := client.Auth("alice", "hunter2"); err != nil {
		return err
	}
	return client.Send("alice@example.test", recipients, message)
}

func TestASendOverImplicitTLSDeliversTheDotStuffedMessage(t *testing.T) {
	server := newFakeServer(t)
	server.implicit = true
	message := []byte("Subject: hi\r\n\r\n.leading dot\r\nbody\r\n")
	if err := sendTo(t, server, true, []string{"bob@example.test"}, message); err != nil {
		t.Fatalf("send = %v", err)
	}
	if got := string(server.delivered()); got != string(message) {
		t.Fatalf("delivered = %q, want %q", got, message)
	}
}

func TestASendAfterSTARTTLSDeliversTheMessage(t *testing.T) {
	server := newFakeServer(t)
	message := []byte("Subject: hi\r\n\r\nbody\r\n")
	if err := sendTo(t, server, false, []string{"bob@example.test"}, message); err != nil {
		t.Fatalf("send = %v", err)
	}
	if !server.sawCommand("STARTTLS") {
		t.Fatal("STARTTLS was not negotiated")
	}
}

func TestAServerWithoutSTARTTLSIsRefusedBeforeAnyCredential(t *testing.T) {
	server := newFakeServer(t)
	server.starttls = false
	err := sendTo(t, server, false, []string{"bob@example.test"}, []byte("x\r\n"))
	if !errors.Is(err, ErrNoSTARTTLS) {
		t.Fatalf("send = %v, want ErrNoSTARTTLS", err)
	}
	if server.sawCommand("AUTH") {
		t.Fatal("the credential was sent without encryption")
	}
}

func TestARefusedSenderSendsNothingAndReportsTheStage(t *testing.T) {
	server := newFakeServer(t)
	server.refuseSender = true
	err := sendTo(t, server, false, []string{"bob@example.test"}, []byte("x\r\n"))
	refused, ok := errors.AsType[*RefusedError](err)
	if !ok || refused.Stage != "sender" || refused.Code != 550 {
		t.Fatalf("send = %v, want a sender refusal with code 550", err)
	}
	if server.sawCommand("DATA") {
		t.Fatal("DATA was sent after a refused sender")
	}
}

func TestOneRefusedRecipientSendsNothing(t *testing.T) {
	server := newFakeServer(t)
	server.refuseRCPT = "carol"
	err := sendTo(t, server, false, []string{"bob@example.test", "carol@example.test"}, []byte("x\r\n"))
	refused, ok := errors.AsType[*RefusedError](err)
	if !ok || refused.Stage != "recipient" {
		t.Fatalf("send = %v, want a recipient refusal", err)
	}
	if server.sawCommand("DATA") {
		t.Fatal("DATA was sent with a refused recipient")
	}
}

func TestAConnectionCutAfterTheDataEndIsUncertain(t *testing.T) {
	server := newFakeServer(t)
	server.cutAfterData = true
	err := sendTo(t, server, false, []string{"bob@example.test"}, []byte("x\r\n"))
	if _, uncertain := errors.AsType[*UncertainError](err); !uncertain {
		t.Fatalf("send = %v, want an uncertain departure", err)
	}
}

func TestATemporaryAuthRefusalIsNotAFinalLoginFailure(t *testing.T) {
	server := newFakeServer(t)
	server.loginCode = "454"
	server.loginReply = "try again later"
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Auth("alice", "hunter2"); !errors.Is(err, ErrAuthTemporary) {
		t.Fatalf("auth = %v, want ErrAuthTemporary", err)
	}
}

func TestALoginRefusalDoesNotEchoTheServerText(t *testing.T) {
	server := newFakeServer(t)
	server.loginReply = "bad password hunter2"
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	err = client.Auth("alice", "hunter2")
	if !errors.Is(err, ErrLogin) {
		t.Fatalf("auth = %v, want ErrLogin", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("auth error leaks the password: %v", err)
	}
}

func TestAPinnedCertificateMismatchIsRefused(t *testing.T) {
	server := newFakeServer(t)
	config := server.config(false)
	wrong := [32]byte{1}
	config.Pin = &wrong
	_, err := Dial(context.Background(), config)
	if _, certificate := errors.AsType[*tlsverify.CertificateError](err); !certificate {
		t.Fatalf("dial = %v, want a certificate refusal", err)
	}
}

func TestACredentialWithALineBreakIsRefusedBeforeBeingSent(t *testing.T) {
	server := newFakeServer(t)
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Auth("alice\r\nRCPT TO:<x@y.test>", "hunter2"); !errors.Is(err, ErrCredential) {
		t.Fatalf("auth = %v, want a refused credential", err)
	}
	if server.sawCommand("RCPT") {
		t.Fatal("an injected command reached the server")
	}
}

func TestAServerWithoutAUTHPLAINIsRefusedBeforeThePassword(t *testing.T) {
	server := newFakeServer(t)
	server.authPlain = false
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Auth("alice", "hunter2"); !errors.Is(err, ErrNoAuth) {
		t.Fatalf("auth = %v, want ErrNoAuth", err)
	}
	if server.sawCommand("AUTH") {
		t.Fatal("the password was sent without AUTH PLAIN")
	}
}

func TestAMessageOverTheSizeLimitIsRefusedBeforeAnyCommand(t *testing.T) {
	server := newFakeServer(t)
	err := sendTo(t, server, false, []string{"bob@example.test"}, make([]byte, MaxMessageBytes+1))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("send = %v, want ErrTooLarge", err)
	}
	if server.sawCommand("MAIL") {
		t.Fatal("MAIL was sent for an oversized message")
	}
}

func TestPlaintextSentAfterTheSTARTTLSReplyIsRefusedBeforeAnyCredential(t *testing.T) {
	server := newFakeServer(t)
	server.smuggle = true
	err := sendTo(t, server, false, []string{"bob@example.test"}, []byte("x\r\n"))
	if !errors.Is(err, ErrPlaintext) {
		t.Fatalf("err = %v, want ErrPlaintext", err)
	}
	if server.sawCommand("AUTH") {
		t.Fatal("the password was sent after plaintext from the server")
	}
}

func sendAfterData(t *testing.T, answer string) error {
	t.Helper()
	server := newFakeServer(t)
	server.dataReply = answer
	return sendTo(t, server, false, []string{"bob@example.test"}, []byte("x\r\n"))
}

func TestANonFinalAnswerAfterTheDataIsUncertainAndNeverRetried(t *testing.T) {
	for _, answer := range []string{"150 keep going", "354 send more"} {
		if _, uncertain := errors.AsType[*UncertainError](sendAfterData(t, answer)); !uncertain {
			t.Fatalf("answer %q after the data: send is not an uncertain departure", answer)
		}
	}
}

func TestATemporaryAnswerAfterTheDataIsARefusalToRetry(t *testing.T) {
	refused, ok := errors.AsType[*RefusedError](sendAfterData(t, "451 try later"))
	if !ok || refused.Code != 451 {
		t.Fatalf("answer 451 after the data: send is not a retryable refusal with code 451")
	}
}

func TestAPermanentAnswerAfterTheDataIsARefusal(t *testing.T) {
	refused, ok := errors.AsType[*RefusedError](sendAfterData(t, "554 rejected"))
	if !ok || refused.Code != 554 {
		t.Fatalf("answer 554 after the data: send is not a refusal with code 554")
	}
}

func TestTheFinalAnswerIsAwaitedWithinTheFinalTimeout(t *testing.T) {
	server := newFakeServer(t)
	server.dataDelay = 2500 * time.Millisecond
	config := server.config(false)
	config.Timeouts = Timeouts{Handshake: 10 * time.Second, Command: time.Second, Final: 30 * time.Second}
	client, err := Dial(context.Background(), config)
	if err != nil {
		t.Fatalf("dial = %v", err)
	}
	defer client.Close()
	if err := client.Auth("alice", "hunter2"); err != nil {
		t.Fatalf("auth = %v", err)
	}
	if err := client.Send("alice@example.test", []string{"bob@example.test"}, []byte("x\r\n")); err != nil {
		t.Fatalf("send = %v, want the final answer read within Final", err)
	}
}

func TestALineBreakInTheSenderAddressIsRefusedBeforeAnyEnvelopeCommand(t *testing.T) {
	server := newFakeServer(t)
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Auth("alice", "hunter2"); err != nil {
		t.Fatal(err)
	}
	err = client.Send("alice@example.test\r\nRCPT:x@y.test", []string{"bob@example.test"}, []byte("Subject: hi\r\n\r\nbody\r\n"))
	if !errors.Is(err, ErrAddress) {
		t.Fatalf("send = %v, want ErrAddress", err)
	}
	if server.sawCommand("MAIL") || server.sawCommand("RCPT") || server.sawCommand("DATA") {
		t.Fatal("an envelope command reached the server for a refused sender")
	}
	if len(server.delivered()) != 0 {
		t.Fatal("a body was sent for a refused sender")
	}
}

func TestALineBreakInARecipientAddressIsRefusedBeforeAnyEnvelopeCommand(t *testing.T) {
	server := newFakeServer(t)
	client, err := Dial(context.Background(), server.config(false))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Auth("alice", "hunter2"); err != nil {
		t.Fatal(err)
	}
	err = client.Send("alice@example.test", []string{"carol@example.test", "bob@example.test\r\nRCPT:x@y.test"}, []byte("Subject: hi\r\n\r\nbody\r\n"))
	if !errors.Is(err, ErrAddress) {
		t.Fatalf("send = %v, want ErrAddress", err)
	}
	if server.sawCommand("MAIL") || server.sawCommand("RCPT") || server.sawCommand("DATA") {
		t.Fatal("an envelope command reached the server for a refused recipient")
	}
	if len(server.delivered()) != 0 {
		t.Fatal("a body was sent for a refused recipient")
	}
}
