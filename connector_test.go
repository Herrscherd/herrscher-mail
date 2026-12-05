package mail

import (
	"context"
	"errors"
	"net/http"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connectortest"
)

const testClientID = "test-client"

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

func mustName(t *testing.T, raw string) contracts.ConnectorName {
	t.Helper()
	name, err := contracts.ParseConnectorName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func testConnector(api string, client *http.Client) *contracts.Connector {
	return newConnector(testClientID, "test-secret", client, api)
}

func TestTheConnectorPassesItsDeclarationCheck(t *testing.T) {
	connectortest.CheckConnectorDeclarations(t, testConnector("http://unused.invalid", http.DefaultClient))
}

func TestTheConnectorOnlyReadsAndDeclaresNoWriteOperation(t *testing.T) {
	connector := testConnector("http://unused.invalid", http.DefaultClient)
	names := make(map[string]bool)
	for _, spec := range connector.Operations() {
		names[spec.Name] = true
		if spec.Effect != contracts.EffectRead {
			t.Errorf("operation %s has effect %v, want read", spec.Name, spec.Effect)
		}
	}
	for _, want := range []string{operationLs, operationRead, operationLabels} {
		if !names[want] {
			t.Errorf("operation %s is not declared", want)
		}
	}
	if len(names) != 3 {
		t.Errorf("declared operations = %v, want exactly ls, read and labels", names)
	}
}

func TestTheGmailKindAsksForReadOnlyScopeOnly(t *testing.T) {
	kinds := kinds(testClientID, "test-secret")
	if len(kinds) != 1 || kinds[0].Name != kindGmail {
		t.Fatalf("kinds = %+v, want only gmail", kinds)
	}
	scopes := kinds[0].OAuth.Scopes
	if len(scopes) != 1 || scopes[0] != gmailReadScope {
		t.Errorf("scopes = %v, want only %s", scopes, gmailReadScope)
	}
}
