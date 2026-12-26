package mail

import (
	"context"
	"errors"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
)

var errVault = errors.New("vault unavailable")

type failingVault struct {
	noSecrets
}

func (failingVault) Secret(context.Context, string) (contracts.ConnectorSecret, error) {
	return contracts.ConnectorSecret{}, errVault
}

func TestAMissingOrFailingAccessTokenIsNeverPresentedAsAnUnsentWrite(t *testing.T) {
	missing := &account{files: disk.OSFiles()}
	if _, err := missing.accessToken(context.Background()); !errors.Is(err, ErrSignInExpired) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("no secrets: %v, want ErrSignInExpired and no ErrConnectorUnsent", err)
	}
	failing := &account{secrets: failingVault{}, files: disk.OSFiles()}
	if _, err := failing.accessToken(context.Background()); !errors.Is(err, errVault) || errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("vault failure: %v, want the vault error and no ErrConnectorUnsent", err)
	}
}

func TestAWriteWithoutAnAccessTokenIsReportedAsUnsent(t *testing.T) {
	fake, _, connector, config := writeMailbox(t)
	instance, err := connector.Build(context.Background(), config, failingVault{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := instance.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "0a1", paramTo: choiceRead})
	_, err = instance.Run(context.Background(), operationMark, call)
	if !errors.Is(err, errVault) || !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Errorf("a write without a token = %v, want the vault error and ErrConnectorUnsent", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes sent without a token", got)
	}
}
