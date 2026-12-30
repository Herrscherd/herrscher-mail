package mail

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/tlsverify"
)

func TestEachIMAPErrorBecomesItsKeyedError(t *testing.T) {
	cause := errors.New("connection reset")
	cases := []struct {
		name    string
		in      error
		wantIs  []error
		wantKey string
		text    string
	}{
		{name: "malformed", in: imap.ErrMalformed, wantIs: []error{ErrIMAPMalformed}, wantKey: keyIMAPMalformed, text: ErrIMAPMalformed.Error()},
		{name: "oversized", in: imap.ErrOversized, wantIs: []error{ErrIMAPOversized}, wantKey: keyIMAPOversized, text: ErrIMAPOversized.Error()},
		{name: "refused", in: imap.ErrRefused, wantIs: []error{ErrIMAPRefused}, wantKey: keyIMAPRefused, text: ErrIMAPRefused.Error()},
		{name: "login", in: imap.ErrLogin, wantIs: []error{ErrIMAPLogin}, wantKey: keyIMAPLogin, text: ErrIMAPLogin.Error()},
		{name: "no STARTTLS", in: imap.ErrNoSTARTTLS, wantIs: []error{ErrIMAPNoSTARTTLS}, wantKey: keyIMAPNoSTARTTLS, text: ErrIMAPNoSTARTTLS.Error()},
		{name: "plaintext", in: imap.ErrPlaintext, wantIs: []error{ErrIMAPPlaintext}, wantKey: keyIMAPPlaintext, text: ErrIMAPPlaintext.Error()},
		{name: "not ASCII", in: imap.ErrNonASCII, wantIs: []error{ErrIMAPNonASCII}, wantKey: keyIMAPNonASCII, text: ErrIMAPNonASCII.Error()},
		{name: "credential", in: imap.ErrCredential, wantIs: []error{ErrIMAPSetting}, wantKey: keyIMAPSetting, text: ErrIMAPSetting.Error()},
		{name: "line break", in: imap.ErrLineBreak, wantIs: []error{ErrIMAPFolderName}, wantKey: keyIMAPFolderName, text: ErrIMAPFolderName.Error()},
		{name: "wrapped", in: fmt.Errorf("examine: %w", imap.ErrRefused), wantIs: []error{ErrIMAPRefused}, wantKey: keyIMAPRefused, text: ErrIMAPRefused.Error()},
		{name: "network", in: &imap.NetworkError{Cause: cause}, wantIs: []error{ErrIMAPNetwork, cause}, wantKey: keyIMAPNetwork, text: ErrIMAPNetwork.Error() + ": connection reset"},
		{name: "certificate", in: &tlsverify.CertificateError{Seen: "ab12", Cause: cause}, wantIs: []error{cause}, wantKey: keyIMAPCertificate, text: "the certificate of the IMAP server is refused, its SHA-256 is ab12"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := translateIMAPError(tc.in)
			for _, want := range tc.wantIs {
				if !errors.Is(got, want) {
					t.Errorf("translateIMAPError = %v, want it to hold %v", got, want)
				}
			}
			keyed, found := errors.AsType[interface {
				error
				MessageKey() string
			}](got)
			if !found || keyed.MessageKey() != tc.wantKey {
				t.Errorf("translateIMAPError = %v, want the key %s", got, tc.wantKey)
			}
			if got.Error() != tc.text {
				t.Errorf("text = %q, want %q", got.Error(), tc.text)
			}
		})
	}
}

func TestAnErrorOutsideTheIMAPProtocolIsReturnedUnchanged(t *testing.T) {
	other := errors.New("not an IMAP error")
	if got := translateIMAPError(other); !errors.Is(got, other) {
		t.Errorf("translateIMAPError = %v, want the error unchanged", got)
	}
	if got := translateIMAPError(nil); got != nil {
		t.Errorf("translateIMAPError(nil) = %v, want nil", got)
	}
}

func TestEveryIMAPCommandOnALostConnectionReportsTheKeyedNetworkError(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	link, err := dialIMAP(t.Context(), *imapSettingsOf(t, a))
	if err != nil {
		t.Fatal(err)
	}
	link.close()
	commands := map[string]func() error{
		"login":     func() error { return link.login("reader", "pw") },
		"list":      func() error { _, err := link.list(); return err },
		"examine":   func() error { _, err := link.examine("INBOX"); return err },
		"search":    func() error { _, err := link.searchAll(); return err },
		"headers":   func() error { _, err := link.fetchHeaders([]uint32{1}); return err },
		"addresses": func() error { _, _, err := link.fetchAddresses(1); return err },
		"body":      func() error { _, _, err := link.fetchBody(1); return err },
		"flags":     func() error { _, err := link.fetchFlags([]uint32{1}, 0); return err },
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			if err := command(); !errors.Is(err, ErrIMAPNetwork) {
				t.Errorf("%s = %v, want ErrIMAPNetwork", name, err)
			}
		})
	}
}
