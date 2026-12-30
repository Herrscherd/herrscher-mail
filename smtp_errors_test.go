package mail

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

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

func TestTheRefusalMessageInFrenchNamesOnlyTheCode(t *testing.T) {
	refused, ok := errors.AsType[*smtpRefusedError](translateSMTPError(&smtp.RefusedError{Code: 550, Stage: "RCPT"}))
	if !ok {
		t.Fatal("the refusal is not translated to its message")
	}
	want := "le serveur SMTP a refusé le message avec le code 550"
	if got := frenchCatalogText(t, refused.MessageKey(), refused.MessageParams()); got != want {
		t.Fatalf("French text = %q, want %q", got, want)
	}
}

func frenchCatalogText(t *testing.T, key string, params map[string]any) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("locales", "fr.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		ID    string `json:"id"`
		Other string `json:"other"`
	}
	if err := json.Unmarshal(content, &entries); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.ID != key {
			continue
		}
		tmpl, err := template.New(key).Option("missingkey=error").Parse(entry.Other)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := tmpl.Execute(&out, params); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	t.Fatalf("the French catalog has no text for %q", key)
	return ""
}
