package mail

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type refusedSends struct {
	next     http.RoundTripper
	attempts *atomic.Int32
}

func (r refusedSends) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/messages/send") {
		r.attempts.Add(1)
		return nil, errors.New("connection refused")
	}
	return r.next.RoundTrip(req)
}

func TestAnUnsentRefusalWaitsBeforeItsNextAttempt(t *testing.T) {
	fake := newFakeGmail()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	var attempts atomic.Int32
	client := &http.Client{Transport: refusedSends{next: server.Client().Transport, attempts: &attempts}}
	conn := newConnector(client, server.Client(), server.URL+"/users/me", time.Millisecond, time.Hour)
	config := connector.Config{
		Instance: mustName(t), Kind: kindGmail, Dir: t.TempDir(),
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}},
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	instance, err := conn.Build(t.Context(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})

	first := queuedDraft(t, instance, config)
	backdate(t, config, first.ID, time.Now().Add(-time.Second))
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts after the first pass = %d, want 1", got)
	}
	if record := recordOf(t, config, first.ID); record.State != mailbox.OutgoingQueued {
		t.Fatalf("state = %s, want queued after an unsent refusal", record.State)
	}

	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts during the retry wait = %d, want still 1", got)
	}

	second := queuedDraft(t, instance, config)
	backdate(t, config, second.ID, time.Now().Add(-time.Second))
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts for a new message = %d, want 2", got)
	}
}
