package mail

import (
	"errors"
	"io"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/smtp"
	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

func imapSettingsWith(t *testing.T, extra map[string]string) connector.Config {
	t.Helper()
	settings := map[string]string{settingHost: "imap.example.test", settingUser: "alice@example.test"}
	for key, value := range extra {
		settings[key] = value
	}
	return connector.Config{Instance: mustName(t), Kind: kindIMAP, Settings: contracts.PluginConfig{Settings: settings}, Dir: t.TempDir()}
}

func TestAnIMAPMailboxSendsOnlyOnceSMTPIsConfiguredAndNeverRunsRules(t *testing.T) {
	unconfigured := imapAccount(t, imapSettingsWith(t, nil), "")
	if err := unconfigured.refuseSends(); !errors.Is(err, ErrIMAPReadOnly) {
		t.Fatalf("send without SMTP = %v, want ErrIMAPReadOnly", err)
	}
	configured := imapAccount(t, imapSettingsWith(t, map[string]string{settingSMTPHost: "smtp.example.test"}), "")
	if err := configured.refuseSends(); err != nil {
		t.Fatalf("send with SMTP = %v, want none", err)
	}
	if err := configured.refuseRules(); !errors.Is(err, ErrIMAPReadOnly) {
		t.Fatalf("rules on IMAP = %v, want ErrIMAPReadOnly", err)
	}
}

func TestSMTPDefaultsToSTARTTLSOnThePort587AndTLSOnThePort465(t *testing.T) {
	starttls, err := parseIMAPSettings(imapSettingsWith(t, map[string]string{settingSMTPHost: "smtp.example.test"}).Settings)
	if err != nil {
		t.Fatal(err)
	}
	if starttls.smtp.port != "587" || starttls.smtp.implicit {
		t.Fatalf("starttls default = %+v, want port 587 without implicit TLS", starttls.smtp)
	}
	implicit, err := parseIMAPSettings(imapSettingsWith(t, map[string]string{settingSMTPHost: "smtp.example.test", settingSMTPSecurity: securityTLS}).Settings)
	if err != nil {
		t.Fatal(err)
	}
	if implicit.smtp.port != "465" || !implicit.smtp.implicit {
		t.Fatalf("tls default = %+v, want port 465 with implicit TLS", implicit.smtp)
	}
}

func TestAnUnknownSMTPSecurityIsRefused(t *testing.T) {
	_, err := parseIMAPSettings(imapSettingsWith(t, map[string]string{settingSMTPHost: "smtp.example.test", settingSMTPSecurity: "none"}).Settings)
	if !errors.Is(err, ErrSMTPInsecure) {
		t.Fatalf("parse = %v, want ErrSMTPInsecure", err)
	}
}

func TestOnlyARefusalBeforeTheDataOrARefusedRecipientIsSettledAsRefused(t *testing.T) {
	refused := &smtp.RefusedError{Code: 550, Stage: "recipient"}
	if err := classifySMTPSend(refused); !errors.Is(err, errSendRefused) || errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("550 = %v, want a refusal that is not retried", err)
	}
	temporary := &smtp.RefusedError{Code: 451, Stage: "recipient"}
	if err := classifySMTPSend(temporary); !errors.Is(err, connector.ErrUnsent) || errors.Is(err, errSendRefused) {
		t.Fatalf("451 = %v, want a retry without a refusal", err)
	}
	if err := classifySMTPSend(smtp.ErrAddress); !errors.Is(err, errSendRefused) {
		t.Fatalf("bad address = %v, want a refusal", err)
	}
}

func TestAnUncertainDepartureIsNeverRetriedNorRefused(t *testing.T) {
	err := classifySMTPSend(&smtp.UncertainError{Cause: io.ErrUnexpectedEOF})
	if errors.Is(err, connector.ErrUnsent) || errors.Is(err, errSendRefused) {
		t.Fatalf("uncertain = %v, want neither a retry nor a refusal", err)
	}
	var uncertain *smtp.UncertainError
	if !errors.As(err, &uncertain) {
		t.Fatalf("uncertain = %v, want the uncertain departure kept", err)
	}
}

func TestANetworkFailureBeforeTheDataIsRetried(t *testing.T) {
	err := classifySMTPSend(&smtp.NetworkError{Cause: io.EOF})
	if !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("network = %v, want a retry", err)
	}
}

func TestTheSMTPLoginAndCertificateErrorsNeverCarryTheServerText(t *testing.T) {
	if got := translateSMTPError(smtp.ErrLogin); !errors.Is(got, ErrSMTPLogin) {
		t.Fatalf("login = %v, want the login message", got)
	}
	cert := &tlsverify.CertificateError{Seen: "ab12", Cause: errors.New("unknown authority")}
	translated := translateSMTPError(cert)
	if translated == nil || translated.Error() != "the certificate of the SMTP server is refused, its SHA-256 is ab12" {
		t.Fatalf("certificate = %v", translated)
	}
}

func sentCopyProvider(t *testing.T, fake *fakeIMAP) *imapProvider {
	t.Helper()
	config := imapConfig(t, fake, securityTLS, map[string]string{settingSMTPHost: "smtp.example.test", settingFingerprint: fake.leaf})
	provider, isIMAP := imapAccount(t, config, fakeIMAPPassword).provider.(*imapProvider)
	if !isIMAP {
		t.Fatal("the account is not an IMAP mailbox")
	}
	return provider
}

func TestASentCopyIsAppendedOnceAndNeverTwiceForTheSameMessageID(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	sent := fake.addFolder("Sent", `\HasNoChildren \Sent`)
	transport := smtpTransport{mailbox: sentCopyProvider(t, fake)}
	raw := []byte("Message-ID: <one@example.test>\r\nSubject: hi\r\n\r\nbody\r\n")
	if err := transport.keep(t.Context(), "<one@example.test>", raw); err != nil {
		t.Fatalf("first copy = %v, want nil", err)
	}
	if got := fake.uidsIn(sent); len(got) != 1 {
		t.Fatalf("copies in Sent after the first keep = %v, want one", got)
	}
	if err := transport.keep(t.Context(), "<one@example.test>", raw); err != nil {
		t.Fatalf("second copy = %v, want nil", err)
	}
	if got := fake.uidsIn(sent); len(got) != 1 {
		t.Fatalf("copies in Sent after the second keep = %v, want still one", got)
	}
}

func TestACopyWithoutASentFolderIsReportedAsGone(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	transport := smtpTransport{mailbox: sentCopyProvider(t, fake)}
	err := transport.keep(t.Context(), "<two@example.test>", []byte("Message-ID: <two@example.test>\r\n\r\nx\r\n"))
	if !errors.Is(err, ErrSentFolderGone) {
		t.Fatalf("keep without Sent = %v, want ErrSentFolderGone", err)
	}
}

func TestTheSMTPTransportNeverCarriesABccHeader(t *testing.T) {
	if (smtpTransport{}).carriesBcc() {
		t.Fatal("the SMTP transport writes a Bcc header into the message it sends")
	}
}
