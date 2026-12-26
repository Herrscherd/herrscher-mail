package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const declarationGolden = "testdata/declaration.golden"

func TestTheDeclarationMatchesTheGolden(t *testing.T) {
	want, err := os.ReadFile(declarationGolden)
	if err != nil {
		t.Fatal(err)
	}
	got := renderDeclaration(t, testConnector("http://unused.invalid", http.DefaultClient))
	if got != string(want) {
		t.Errorf("the declaration differs from %s, got:\n%s", declarationGolden, got)
	}
}

func renderDeclaration(t *testing.T, connector *contracts.Connector) string {
	t.Helper()
	var out strings.Builder
	fmt.Fprintf(&out, "family %s\n", connector.Family())
	kinds := connector.Kinds()
	for index := range kinds {
		writeKind(&out, &kinds[index])
	}
	for _, spec := range connector.Operations() {
		writeOperation(&out, spec)
	}
	writeHooks(t, &out, connector)
	return out.String()
}

func writeKind(out *strings.Builder, kind *contracts.ConnectorKind) {
	fmt.Fprintf(out, "kind %s help=%s sign_in=%s linked=%t host_setting=%s default_host=%s interactive=%t pages_install=%s pages_revoke=%s\n",
		kind.Name, kind.Help, kind.SignIn, kind.Linked, kind.HostSetting, kind.DefaultHost, kind.Interactive != nil, kind.Pages.Install, kind.Pages.Revoke)
	writeEndpoint(out, "oauth", kind.OAuth)
	writeEndpoint(out, "renewal", kind.Renewal)
	for _, setting := range kind.Settings {
		fmt.Fprintf(out, "  setting %s help=%s required=%t secret=%t sign_in_only=%t\n",
			setting.Key, setting.Help, setting.Required, setting.Secret, setting.SignInOnly)
	}
}

func writeEndpoint(out *strings.Builder, label string, endpoint contracts.OAuthEndpoint) {
	fmt.Fprintf(out, "  %s auth_url=%s token_url=%s client_id_setting=%s client_id_set=%t public_secret_set=%t revocation_url=%s scopes=%q\n",
		label, endpoint.AuthURL, endpoint.TokenURL, endpoint.ClientIDSetting, endpoint.ClientID != "", endpoint.PublicClientSecret != "", endpoint.RevocationURL, endpoint.Scopes)
}

func writeOperation(out *strings.Builder, spec contracts.OperationSpec) {
	fmt.Fprintf(out, "operation %s help=%s resource=%s effect=%s proposable=%t stream=%t max_bytes=%d max_data_bytes=%d\n",
		spec.Name, spec.Help, spec.Resource, spec.Effect, spec.Proposable, spec.Stream, spec.MaxBytes, spec.MaxDataBytes)
	if spec.Occupations != nil {
		fmt.Fprintf(out, "  occupations from=%s to=%s\n", spec.Occupations.From, spec.Occupations.To)
	}
	for _, param := range spec.Params {
		fmt.Fprintf(out, "  param %s help=%s role=%s required=%t operator_only=%t\n",
			param.Name, param.Help, param.Role, param.Required, param.OperatorOnly)
	}
}

func writeHooks(t *testing.T, out *strings.Builder, connector *contracts.Connector) {
	t.Helper()
	ctx := context.Background()
	name := mustName(t)
	config := contracts.ConnectorConfig{Instance: name, Kind: kindGmail}

	holdsDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(holdsDir, name.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := connector.Holds(ctx, holdsDir, name)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(out, "hook holds present=%t\n", held)

	forgetDir := t.TempDir()
	forgetPath := filepath.Join(forgetDir, name.String())
	if err = os.Mkdir(forgetPath, 0o700); err != nil {
		t.Fatal(err)
	}
	config.Dir = forgetDir
	if err = connector.Forget(ctx, config); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(forgetPath)
	fmt.Fprintf(out, "hook forget present=%t\n", errors.Is(statErr, os.ErrNotExist))

	_, tool, err := connector.Tool(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(out, "hook tool present=%t\n", tool)

	fmt.Fprintf(out, "hook sync present=%t every=%s\n", connector.SyncEvery() != 0, connector.SyncEvery())
	fmt.Fprintf(out, "hook notify present=%t every=%s\n", connector.NotifyEvery() != 0, connector.NotifyEvery())

	ackDir := t.TempDir()
	ackRoot := filepath.Join(ackDir, name.String())
	if err = os.Mkdir(ackRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	store := draftStore(ackRoot)
	if err = store.raiseNotice(mailbox.Notice{ID: "probe", Key: "probe"}); err != nil {
		t.Fatal(err)
	}
	state, err := store.Notices()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.recordDelivered(state.Pending); err != nil {
		t.Fatal(err)
	}
	config.Dir = ackDir
	if err = connector.Acknowledge(ctx, config, nil, []string{"probe"}); err != nil {
		t.Fatal(err)
	}
	state, err = store.Notices()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(out, "hook acknowledge present=%t\n", len(state.Pending) == 0)

	_, peerErr := connector.Peer(ctx, config, nil)
	fmt.Fprintf(out, "hook peer present=%t\n", !errors.Is(peerErr, contracts.ErrPeerNotOffered))

	peers, err := connector.DeclaredPeers(contracts.PluginConfig{})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(out, "hook declare_peers peers=%d\n", len(peers))
}
