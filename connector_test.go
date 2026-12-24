package mail

import (
	"context"
	"errors"
	"net/http"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connectortest"
	"github.com/Herrscherd/herrscher-contracts/i18n"
)

type tokenSecrets struct {
	token string
}

func (s tokenSecrets) Secret(_ context.Context, key string) (contracts.ConnectorSecret, error) {
	if key != contracts.ConnectorAccessToken {
		return contracts.ConnectorSecret{}, contracts.ErrConnectorSecretMissing
	}
	return contracts.NewConnectorSecret(s.token)
}

func (tokenSecrets) Replace(context.Context, string, contracts.ConnectorSecret) error {
	return errors.New("the mail connector replaces no secret")
}

func mustName(tb testing.TB, raw string) contracts.ConnectorName {
	tb.Helper()
	name, err := contracts.ParseConnectorName(raw)
	if err != nil {
		tb.Fatal(err)
	}
	return name
}

func testConnector(api string, client *http.Client) *contracts.Connector {
	return newConnector(client, client, api, defaultBackoff)
}

func TestTheConnectorPassesItsDeclarationCheck(t *testing.T) {
	connectortest.CheckConnectorDeclarations(t, testConnector("http://unused.invalid", http.DefaultClient))
}

func TestTheConnectorDeclaresReadDraftAndSendButOnlyReadsAreActive(t *testing.T) {
	connector := testConnector("http://unused.invalid", http.DefaultClient)
	effects := make(map[string]contracts.Effect)
	for _, spec := range connector.Operations() {
		effects[spec.Name] = spec.Effect
	}
	wantEffects := map[string]contracts.Effect{
		operationLs:         contracts.EffectRead,
		operationSearch:     contracts.EffectRead,
		operationRead:       contracts.EffectRead,
		operationLabels:     contracts.EffectRead,
		operationFolders:    contracts.EffectRead,
		operationMark:       contracts.EffectWrite,
		operationLabel:      contracts.EffectWrite,
		operationMove:       contracts.EffectWrite,
		operationSnooze:     contracts.EffectWrite,
		operationDraft:      contracts.EffectWrite,
		operationDrafts:     contracts.EffectRead,
		operationDraftRead:  contracts.EffectRead,
		operationAttach:     contracts.EffectWrite,
		operationDetach:     contracts.EffectWrite,
		operationDiscard:    contracts.EffectWrite,
		operationCheck:      contracts.EffectRead,
		operationRules:      contracts.EffectRead,
		operationRuleSet:    contracts.EffectAdmin,
		operationRuleRemove: contracts.EffectAdmin,
		operationRuleTest:   contracts.EffectRead,
		operationSend:       contracts.EffectSend,
	}
	for name, want := range wantEffects {
		got, declared := effects[name]
		if !declared {
			t.Errorf("operation %s is not declared", name)
		}
		if got != want {
			t.Errorf("operation %s has effect %v, want %v", name, got, want)
		}
	}
	if len(effects) != len(wantEffects) {
		t.Errorf("declared operations = %v, want exactly %d", effects, len(wantEffects))
	}
}

func TestTheGmailKindAsksForTheModifyScopeOnly(t *testing.T) {
	kinds := kinds()
	if len(kinds) != 1 || kinds[0].Name != kindGmail {
		t.Fatalf("kinds = %+v, want only gmail", kinds)
	}
	if kinds[0].OAuth.ClientIDSetting != settingClientID || kinds[0].OAuth.ClientID != "" {
		t.Errorf("client id = %q with setting %q, want no built in value and the setting %s", kinds[0].OAuth.ClientID, kinds[0].OAuth.ClientIDSetting, settingClientID)
	}
	scopes := kinds[0].OAuth.Scopes
	if len(scopes) != 1 || scopes[0] != gmailModifyScope {
		t.Errorf("scopes = %v, want only %s", scopes, gmailModifyScope)
	}
}

func TestSendIsRefusedWithALocalizedErrorNeverASilentSuccess(t *testing.T) {
	instance, _, config := builtMailbox(t, newFakeGmail())
	catalog, err := i18n.NewCatalog(nil, localeRoot{})
	if err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationSend, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramMailbox: "INBOX"}})
	var keyed interface{ MessageKey() string }
	if !errors.As(err, &keyed) {
		t.Fatalf("send = %+v, %v, want an error carrying a message key", output, err)
	}
	if keyed.MessageKey() != keyUnavailable {
		t.Errorf("send has message key %q, want %q", keyed.MessageKey(), keyUnavailable)
	}
	if !catalog.Has(keyed.MessageKey()) {
		t.Errorf("the catalog has no message %q", keyed.MessageKey())
	}
}

func TestDraftOutsideTheDraftsFolderIsRefused(t *testing.T) {
	instance, _, config := builtMailbox(t, newFakeGmail())
	folder, err := contracts.ParseScopedPath("Brouillons")
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Run(context.Background(), operationDraft, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramMailbox: "INBOX"}, Paths: map[string]contracts.ScopedPath{paramFolder: folder}})
	var keyed interface{ MessageKey() string }
	if !errors.As(err, &keyed) || keyed.MessageKey() != keyUnknownFolder {
		t.Fatalf("draft outside drafts = %v, want message key %q", err, keyUnknownFolder)
	}
}
