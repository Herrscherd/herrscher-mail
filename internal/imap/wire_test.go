package imap

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestIMAPLoginRefusesLineBreaks(t *testing.T) {
	c := &Client{}
	if err := c.Login("user\r\nT9 LOGOUT", "pw"); !errors.Is(err, ErrCredential) {
		t.Fatalf("login = %v, want ErrCredential", err)
	}
}

func TestLoginRefusesANonASCIIPasswordBeforeAnyWrite(t *testing.T) {
	c := &Client{}
	if err := c.Login("reader", "mot-de-passe-é"); !errors.Is(err, ErrNonASCII) {
		t.Fatalf("Login = %v, want ErrNonASCII", err)
	}
}

func TestLoginRefusesALineBreakInThePassword(t *testing.T) {
	c := &Client{}
	if err := c.Login("reader", "pw\r\nT9 LOGOUT"); !errors.Is(err, ErrCredential) {
		t.Fatalf("Login = %v, want ErrCredential", err)
	}
}

func TestAnUnusableGreetingIsNotReportedAsALostConnection(t *testing.T) {
	cases := []struct {
		name    string
		reply   string
		want    error
		network bool
	}{
		{name: "malformed", reply: "* OK ready\n", want: ErrMalformed},
		{name: "oversized", reply: "* OK " + strings.Repeat("a", maxQuoted+1) + "\r\n", want: ErrOversized},
		{name: "cut", reply: "* OK rea", want: io.EOF, network: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{reader: bufio.NewReader(strings.NewReader(tc.reply))}
			err := c.greeting()
			if !errors.Is(err, tc.want) {
				t.Fatalf("greeting = %v, want %v", err, tc.want)
			}
			if _, network := errors.AsType[*NetworkError](err); network != tc.network {
				t.Fatalf("greeting = %v, a lost connection = %t, want %t", err, network, tc.network)
			}
		})
	}
}

func TestARefusedCertificateIsNotReportedAsALostConnection(t *testing.T) {
	handshake := fmt.Errorf("handshake: %w", &CertificateError{Seen: "ab12", Cause: errPinMismatch})
	err := networkError(handshake)
	if _, network := errors.AsType[*NetworkError](err); network {
		t.Errorf("networkError = %v, want the refusal of the certificate and no lost connection", err)
	}
	if !errors.Is(err, errPinMismatch) {
		t.Errorf("networkError = %v, want it to hold the cause of the refusal", err)
	}
}
