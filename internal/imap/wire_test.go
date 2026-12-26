package imap

import (
	"errors"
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
