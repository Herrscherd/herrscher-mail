// Package tlsverify holds the one rule that trusts a server certificate, shared by the IMAP and SMTP clients.
package tlsverify

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
)

var errPinMismatch = errors.New("the certificate does not match the pinned fingerprint")

// CertificateError reports a refused server certificate with its SHA-256, so that it can be pinned.
type CertificateError struct {
	Seen  string
	Cause error
}

func (e *CertificateError) Error() string {
	return "the certificate of the server is refused, its SHA-256 is " + e.Seen
}

func (e *CertificateError) Unwrap() error {
	return e.Cause
}

// Config returns the TLS settings of a connection to host, which accept only what Check accepts.
func Config(host string, pin *[sha256.Size]byte) *tls.Config {
	return &tls.Config{
		ServerName:         host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			return Check(state, host, pin)
		},
	}
}

// Check accepts a pinned leaf certificate by its SHA-256, or else a chain that verifies for host.
func Check(state tls.ConnectionState, host string, pin *[sha256.Size]byte) error {
	if len(state.PeerCertificates) == 0 {
		return &CertificateError{Seen: "none", Cause: x509.UnknownAuthorityError{}}
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	seen := hex.EncodeToString(sum[:])
	if pin != nil {
		if !bytes.Equal(sum[:], pin[:]) {
			return &CertificateError{Seen: seen, Cause: errPinMismatch}
		}
		return nil
	}
	intermediates := x509.NewCertPool()
	for _, certificate := range state.PeerCertificates[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: intermediates})
	if err != nil {
		return &CertificateError{Seen: seen, Cause: err}
	}
	return nil
}
