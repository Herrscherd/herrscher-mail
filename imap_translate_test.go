package mail

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
)

func TestEveryIMAPProtocolErrorIsTranslatedToAPackageError(t *testing.T) {
	protocol := []error{
		imap.ErrMalformed,
		imap.ErrOversized,
		imap.ErrRefused,
		imap.ErrLogin,
		imap.ErrNoSTARTTLS,
		imap.ErrPlaintext,
		imap.ErrNonASCII,
		imap.ErrCredential,
	}
	for _, from := range protocol {
		translated := translateIMAPError(fmt.Errorf("context: %w", from))
		if translated == nil || errors.Is(translated, from) {
			t.Fatalf("translateIMAPError(%v) = %v, want a root error", from, translated)
		}
		if !isRootIMAPError(translated) {
			t.Fatalf("translateIMAPError(%v) = %v, not one of the root IMAP errors", from, translated)
		}
	}
}

func isRootIMAPError(err error) bool {
	for _, translation := range imapTranslations {
		if err == translation.to {
			return true
		}
	}
	return false
}

func TestTranslatedIMAPErrorsKeepTheirPackageMeaning(t *testing.T) {
	for _, translation := range imapTranslations {
		if got := translateIMAPError(translation.from); got != translation.to {
			t.Fatalf("translateIMAPError(%v) = %v, want %v", translation.from, got, translation.to)
		}
	}
}

func TestNetworkErrorIsTranslatedAndKeepsItsCause(t *testing.T) {
	cause := errors.New("connection reset")
	translated := translateIMAPError(&imap.NetworkError{Cause: cause})
	if !errors.Is(translated, ErrIMAPNetwork) {
		t.Fatalf("translateIMAPError = %v, want ErrIMAPNetwork", translated)
	}
	if !errors.Is(translated, cause) {
		t.Fatalf("translateIMAPError = %v, want the cause kept in the chain", translated)
	}
}

func TestCertificateErrorIsTranslatedWithItsFingerprint(t *testing.T) {
	cause := errors.New("unknown authority")
	translated := translateIMAPError(&imap.CertificateError{Seen: "ab:cd", Cause: cause})
	var certificate *imapCertificateError
	if !errors.As(translated, &certificate) {
		t.Fatalf("translateIMAPError = %v, want an imapCertificateError", translated)
	}
	if certificate.MessageKey() == "" {
		t.Fatal("certificate error has no message key")
	}
	if params := certificate.MessageParams(); params == nil {
		t.Fatal("certificate error has no message params")
	}
	if !errors.Is(translated, cause) {
		t.Fatalf("translateIMAPError = %v, want the cause kept in the chain", translated)
	}
}

func TestUnknownErrorIsReturnedUnchanged(t *testing.T) {
	other := errors.New("not an IMAP error")
	if got := translateIMAPError(other); got != other {
		t.Fatalf("translateIMAPError = %v, want the error unchanged", got)
	}
	if got := translateIMAPError(nil); got != nil {
		t.Fatalf("translateIMAPError(nil) = %v, want nil", got)
	}
}
