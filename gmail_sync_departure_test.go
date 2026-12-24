package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestADueMessageDepartsBetweenThePagesOfAPass(t *testing.T) {
	instance, connector, config, fake := outboxFixture(t)
	for index := range 7 {
		fake.add(gmailMessage(fmt.Sprintf("a%d", index), "Alice <alice@partner.test>", "Sujet", "corps", []string{"INBOX"}, syncWhen()))
	}
	forceListing(t, config)
	draft := queuedDraft(t, instance, config, "external_recipient")
	departedBeforeLastPage := false
	fake.onList = func(f *fakeGmail, start int) {
		switch start {
		case fakeListPage:
			backdate(t, config, draft.ID, time.Now().Add(-time.Second))
		case 2 * fakeListPage:
			departedBeforeLastPage = len(f.sends) == 1
		}
	}
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if !departedBeforeLastPage {
		t.Fatal("the due message waited for the pass to end: it did not leave between two pages")
	}
}

func forceListing(t *testing.T, config contracts.ConnectorConfig) {
	t.Helper()
	path := filepath.Join(instanceRoot(config), syncFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state["cursor"] = ""
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}
