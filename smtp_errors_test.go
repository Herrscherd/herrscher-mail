package mail

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/smtp"
)

type messageKeyed interface {
	MessageKey() string
}

func TestEverySMTPErrorHasItsMessageInBothLocales(t *testing.T) {
	keys := []string{
		keySMTPInsecure, keySMTPSetting, keySMTPFingerprint, keySMTPNoHost, keySMTPLogin, keySMTPAuthTemporary,
		keySMTPNoSTARTTLS, keySMTPNoAuth, keySMTPCertificate, keySMTPRefused, keySMTPNetwork, keySMTPPlaintext,
		keySMTPMalformed, keySMTPOversized, keySMTPNonASCII, keySMTPAccountInvalid, keySMTPLineBreak, keySMTPAddress,
		keySMTPTooLarge, keySentFolder,
	}
	for _, catalog := range []string{"en", "fr"} {
		ids := catalogIDs(t, filepath.Join("locales", catalog+".json"))
		for _, key := range keys {
			if !ids[key] {
				t.Errorf("catalog %s lacks %q", catalog, key)
			}
		}
	}
}

func TestEverySMTPFailureReachesItsMessageKey(t *testing.T) {
	cases := []struct {
		name string
		err  error
		key  string
	}{
		{"login", smtp.ErrLogin, keySMTPLogin},
		{"temporary login", smtp.ErrAuthTemporary, keySMTPAuthTemporary},
		{"no STARTTLS", smtp.ErrNoSTARTTLS, keySMTPNoSTARTTLS},
		{"no AUTH", smtp.ErrNoAuth, keySMTPNoAuth},
		{"plaintext", smtp.ErrPlaintext, keySMTPPlaintext},
		{"malformed", smtp.ErrMalformed, keySMTPMalformed},
		{"oversized", smtp.ErrOversized, keySMTPOversized},
		{"non ASCII", smtp.ErrNonASCII, keySMTPNonASCII},
		{"credential", smtp.ErrCredential, keySMTPAccountInvalid},
		{"line break", smtp.ErrLineBreak, keySMTPLineBreak},
		{"address", smtp.ErrAddress, keySMTPAddress},
		{"too large", smtp.ErrTooLarge, keySMTPTooLarge},
		{"refused", &smtp.RefusedError{Code: 550, Stage: "RCPT"}, keySMTPRefused},
		{"network", &smtp.NetworkError{Cause: errors.New("reset")}, keySMTPNetwork},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var keyed messageKeyed
			if !errors.As(translateSMTPError(tc.err), &keyed) || keyed.MessageKey() != tc.key {
				t.Fatalf("translate(%v) carries no %q", tc.err, tc.key)
			}
		})
	}
}
