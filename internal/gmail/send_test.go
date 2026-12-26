package gmail

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestTheSendURLUsesTheUploadPath(t *testing.T) {
	got := sendURL("https://gmail.googleapis.com/gmail/v1/users/me")
	want := "https://gmail.googleapis.com/upload/gmail/v1/users/me/messages/send?uploadType=multipart"
	if got != want {
		t.Fatalf("sendURL = %q, want %q", got, want)
	}
}

func TestARedirectIsNeverFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, pathMessageSend) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		elsewhere.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client := New(server.URL+"/users/me", server.Client(), "token", 0)
	err := client.SendMessage(context.Background(), "", []byte("raw"))
	if err == nil {
		t.Fatal("a redirect was taken as a success")
	}
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("a redirect after the request left is reported as never sent: %v", err)
	}
	if got := elsewhere.Load(); got != 0 {
		t.Errorf("the redirect target was requested %d times", got)
	}
}

func TestTheSendLimitIsReportedWithItsSizeAndLimit(t *testing.T) {
	if err := CheckSize(maxSendBytes); err != nil {
		t.Fatalf("a message at the limit = %v, want nil", err)
	}
	err := CheckSize(maxSendBytes + 1)
	var tooLarge TooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("CheckSize = %v, want TooLargeError", err)
	}
	if tooLarge.Size != maxSendBytes+1 || tooLarge.Limit != maxSendBytes {
		t.Errorf("TooLargeError = %+v, want size %d and limit %d", tooLarge, maxSendBytes+1, maxSendBytes)
	}
}
