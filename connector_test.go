package mail

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"
	"github.com/Herrscherd/herrscher-contracts/connectortest"
)

type tokenSecrets struct {
	token string
}

func (s tokenSecrets) Secret(_ context.Context, key string) (connector.Secret, error) {
	if key != connector.AccessToken {
		return connector.Secret{}, connector.ErrSecretMissing
	}
	return connector.NewSecret(s.token)
}

func (tokenSecrets) Replace(context.Context, string, connector.Secret) error {
	return errors.New("the mail connector replaces no secret")
}

func mustName(tb testing.TB) contracts.ConnectorName {
	tb.Helper()
	name, err := contracts.ParseConnectorName("work")
	if err != nil {
		tb.Fatal(err)
	}
	return name
}

func testConnector(api string, client *http.Client) *connector.Connector {
	return newConnector(client, client, api, defaultBackoff, 0)
}

func TestTheConnectorPassesItsDeclarationCheck(t *testing.T) {
	connectortest.CheckConnectorDeclarations(t, testConnector("http://unused.invalid", http.DefaultClient))
}

func TestTheConnectorDeclaresReadDraftAndSendButOnlyReadsAreActive(t *testing.T) {
	conn := testConnector("http://unused.invalid", http.DefaultClient)
	effects := make(map[string]contracts.Effect)
	for _, spec := range conn.Operations() {
		effects[spec.Name] = spec.Effect
	}
	wantEffects := map[string]contracts.Effect{
		operationLs:           contracts.EffectRead,
		operationSearch:       contracts.EffectRead,
		operationRead:         contracts.EffectRead,
		operationCompare:      contracts.EffectRead,
		operationLabels:       contracts.EffectRead,
		operationFolders:      contracts.EffectRead,
		operationAliases:      contracts.EffectRead,
		operationMark:         contracts.EffectWrite,
		operationLabel:        contracts.EffectWrite,
		operationMove:         contracts.EffectWrite,
		operationSnooze:       contracts.EffectWrite,
		operationDraft:        contracts.EffectWrite,
		operationDrafts:       contracts.EffectRead,
		operationDraftRead:    contracts.EffectRead,
		operationAttach:       contracts.EffectWrite,
		operationDetach:       contracts.EffectWrite,
		operationDiscard:      contracts.EffectWrite,
		operationCheck:        contracts.EffectRead,
		operationSend:         contracts.EffectSend,
		operationSchedule:     contracts.EffectSend,
		operationCancel:       contracts.EffectSend,
		operationOutbox:       contracts.EffectRead,
		operationResolve:      contracts.EffectAdmin,
		operationRules:        contracts.EffectRead,
		operationRuleSet:      contracts.EffectAdmin,
		operationRuleRemove:   contracts.EffectAdmin,
		operationRuleTest:     contracts.EffectRead,
		operationFollowup:     contracts.EffectWrite,
		operationFollowups:    contracts.EffectRead,
		operationThread:       contracts.EffectRead,
		operationDigest:       contracts.EffectWrite,
		operationUntriaged:    contracts.EffectRead,
		operationTriage:       contracts.EffectWrite,
		operationToReply:      contracts.EffectRead,
		operationDayWrite:     contracts.EffectWrite,
		operationDays:         contracts.EffectRead,
		operationDigestRemove: contracts.EffectWrite,
		operationDigests:      contracts.EffectRead,
		operationLink:         contracts.EffectWrite,
		operationUnlink:       contracts.EffectWrite,
		operationLinks:        contracts.EffectRead,
		operationGroups:       contracts.EffectRead,
		operationGroup:        contracts.EffectRead,
		operationWeek:         contracts.EffectRead,
		operationGroupRemove:  contracts.EffectAdmin,
		operationSlots:        contracts.EffectWrite,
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

func TestTheKindsAreExactlyGmailAndIMAP(t *testing.T) {
	var names []string
	for _, kind := range kinds() {
		names = append(names, kind.Name)
	}
	slices.Sort(names)
	if want := []string{kindGmail, kindIMAP}; !slices.Equal(names, want) {
		t.Fatalf("kind names = %v, want exactly %v", names, want)
	}
}

func TestTheGmailKindAsksForTheModifyScopeOnly(t *testing.T) {
	var gmail connector.Kind
	for _, kind := range kinds() {
		if kind.Name == kindGmail {
			gmail = kind
		}
	}
	if gmail.Name != kindGmail {
		t.Fatalf("kinds = %+v, want gmail", kinds())
	}
	if gmail.OAuth.ClientIDSetting != settingClientID || gmail.OAuth.ClientID != "" {
		t.Errorf("client id = %q with setting %q, want no built in value and the setting %s", gmail.OAuth.ClientID, gmail.OAuth.ClientIDSetting, settingClientID)
	}
	scopes := gmail.OAuth.Scopes
	if len(scopes) != 1 || scopes[0] != gmailModifyScope {
		t.Errorf("scopes = %v, want only %s", scopes, gmailModifyScope)
	}
}

func TestDraftOutsideTheDraftsFolderIsRefused(t *testing.T) {
	instance, _, config := builtMailbox(t, newFakeGmail())
	folder, err := connector.ParseScopedPath("Brouillons")
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Run(context.Background(), operationDraft, connector.OperationCall{Target: config.Instance, Values: map[string]string{paramMailbox: "INBOX"}, Paths: map[string]connector.ScopedPath{paramFolder: folder}})
	var keyed interface{ MessageKey() string }
	if !errors.As(err, &keyed) || keyed.MessageKey() != keyUnknownFolder {
		t.Fatalf("draft outside drafts = %v, want message key %q", err, keyUnknownFolder)
	}
}
