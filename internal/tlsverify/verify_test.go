package tlsverify

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const host = "smtp.example.test"

const fixtureDirEnv = "TLSVERIFY_FIXTURE_DIR"

func TestMain(m *testing.M) {
	leaf, rootPEM, err := newFixture()
	if err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "tlsverify-fixture")
	if err != nil {
		panic(err)
	}
	roots := filepath.Join(dir, "roots.pem")
	if err := os.WriteFile(roots, rootPEM, 0o600); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "leaf.der"), leaf.Raw, 0o600); err != nil {
		panic(err)
	}
	if err := os.Setenv("SSL_CERT_FILE", roots); err != nil {
		panic(err)
	}
	if err := os.Setenv(fixtureDirEnv, dir); err != nil {
		panic(err)
	}
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		panic(err)
	}
	os.Exit(code)
}

func issuedLeaf(t *testing.T) *x509.Certificate {
	t.Helper()
	der, err := os.ReadFile(filepath.Join(os.Getenv(fixtureDirEnv), "leaf.der"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func newFixture() (*x509.Certificate, []byte, error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "tlsverify test root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return nil, nil, err
	}
	return leaf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), nil
}

func stateOf(certificates ...*x509.Certificate) tls.ConnectionState {
	return tls.ConnectionState{PeerCertificates: certificates}
}

func TestAValidChainForTheHostIsAccepted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the system roots of Windows come from the certificate store, not from SSL_CERT_FILE")
	}
	issued := issuedLeaf(t)
	if err := Check(stateOf(issued), host, nil); err != nil {
		t.Fatalf("Check = %v, want the chain accepted", err)
	}
}

func TestACertificateForAnotherHostIsRefused(t *testing.T) {
	issued := issuedLeaf(t)
	issuedSum := sha256.Sum256(issued.Raw)
	err := Check(stateOf(issued), "other.example.test", nil)
	certificate, ok := errors.AsType[*CertificateError](err)
	if !ok {
		t.Fatalf("Check = %v, want a CertificateError", err)
	}
	if want := hex.EncodeToString(issuedSum[:]); certificate.Seen != want {
		t.Fatalf("Seen = %q, want the SHA-256 of the refused certificate %q", certificate.Seen, want)
	}
}

func TestACorrectPinIsAcceptedWithoutTheChain(t *testing.T) {
	issued := issuedLeaf(t)
	pin := sha256.Sum256(issued.Raw)
	if err := Check(stateOf(issued), "other.example.test", &pin); err != nil {
		t.Fatalf("Check = %v, want the pinned certificate accepted", err)
	}
}

func TestAWrongPinIsRefusedEvenForTheRightHost(t *testing.T) {
	issued := issuedLeaf(t)
	issuedSum := sha256.Sum256(issued.Raw)
	pin := sha256.Sum256([]byte("another certificate"))
	err := Check(stateOf(issued), host, &pin)
	certificate, ok := errors.AsType[*CertificateError](err)
	if !ok {
		t.Fatalf("Check = %v, want a CertificateError", err)
	}
	if want := hex.EncodeToString(issuedSum[:]); certificate.Seen != want {
		t.Fatalf("Seen = %q, want the SHA-256 of the refused certificate %q", certificate.Seen, want)
	}
}

func TestAConnectionWithoutCertificateIsRefused(t *testing.T) {
	err := Check(stateOf(), host, nil)
	certificate, ok := errors.AsType[*CertificateError](err)
	if !ok {
		t.Fatalf("Check = %v, want a CertificateError", err)
	}
	if certificate.Seen != "none" {
		t.Fatalf("Seen = %q, want none", certificate.Seen)
	}
}
