package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type noSecrets struct{}

func (noSecrets) Secret(context.Context, string) (contracts.ConnectorSecret, error) {
	return contracts.ConnectorSecret{}, contracts.ErrConnectorSecretMissing
}

func (noSecrets) Replace(context.Context, string, contracts.ConnectorSecret) error {
	return errors.New("the mail connector replaces no secret")
}

func storedBankAndFriend(t *testing.T) (*fakeGmail, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	fake := newFakeGmail()
	fake.add(gmailMessage("b01", "Banque <x@bank.example>", "Relevé", "x", []string{"INBOX"}, syncWhen()))
	fake.add(gmailMessage("b02", "Amie <a@friend.example>", "Plan", "y", []string{"INBOX"}, syncWhen().Add(-1)))
	connector, config := mailboxConfigExcluding(t, fake, "other.example")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(storedIDs(t, config), "b01") {
		t.Fatal("the message from bank.example is not stored before the exclusion")
	}
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}}
	return fake, connector, config
}

func TestAnExclusionIsAppliedWhenTheSyncStateIsUnreadable(t *testing.T) {
	fake, connector, config := storedBankAndFriend(t)
	path := filepath.Join(instanceRoot(config), syncFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("an unreadable sync state returned no error")
	}
	ids := storedIDs(t, config)
	if slices.Contains(ids, "b01") {
		t.Error("a message excluded after storage stayed on disk when the sync state was unreadable")
	}
	if !slices.Contains(ids, "b02") {
		t.Error("a message that is not excluded was removed with the unreadable sync state")
	}
}

func TestAnExclusionIsAppliedWhenNoAccessTokenIsAvailable(t *testing.T) {
	_, connector, config := storedBankAndFriend(t)
	if err := connector.Sync(context.Background(), config, noSecrets{}); err == nil {
		t.Fatal("a sync without an access token returned no error")
	}
	ids := storedIDs(t, config)
	if slices.Contains(ids, "b01") {
		t.Error("a message excluded after storage stayed on disk when no access token was available")
	}
	if !slices.Contains(ids, "b02") {
		t.Error("a message that is not excluded was removed when no access token was available")
	}
}
