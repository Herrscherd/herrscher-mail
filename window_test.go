package mail

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestExcludedMessagesDoNotUseUpTheStoredQuota(t *testing.T) {
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fake := &fakeGmail{token: "token"}
	const excludedCount = 150
	for index := range excludedCount {
		fake.messages = append(fake.messages, gmailMessage(fmt.Sprintf("%x", 0x100+index), "x@bank.example", "excluded", "body", nil, when))
	}
	for index := range 3 {
		fake.messages = append(fake.messages, gmailMessage(fmt.Sprintf("%x", 0x800+index), "a@shop.example", "kept", "body", nil, when))
	}
	instance, connector, config := syncedMailbox(t, fake)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, output.Data); len(got) != 3 {
		t.Fatalf("listing holds %d messages, want the 3 kept ones past the %d excluded", len(got), excludedCount)
	}
}

func TestASyncFetchesAndRefreshesAtMostItsPerSyncLimits(t *testing.T) {
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const total = 2*fetchPerSync + 1
	fake := &fakeGmail{token: "token"}
	for index := range total {
		fake.messages = append(fake.messages, gmailMessage(fmt.Sprintf("%x", 0x2000+index), "a@shop.example", "kept", "body", []string{"INBOX"}, when))
	}
	_, connector, config := syncedMailbox(t, fake)
	stored := store{root: filepath.Join(config.Dir, config.Instance.String())}
	sync := func(wantStored int) {
		t.Helper()
		if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
			t.Fatal(err)
		}
		messages, err := stored.messages()
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) != wantStored {
			t.Fatalf("after a sync the store holds %d messages, want %d", len(messages), wantStored)
		}
	}
	sync(fetchPerSync)
	sync(2 * fetchPerSync)
	for index := range fake.messages {
		fake.messages[index].LabelIDs = []string{"STARRED"}
	}
	sync(total)
	refreshed := labelsOf(t, stored, 0x2000)
	untouched := labelsOf(t, stored, 0x2000+refreshPerSync)
	if len(refreshed) != 1 || refreshed[0] != "STARRED" {
		t.Errorf("the first message within the refresh limit has labels %v, want STARRED", refreshed)
	}
	if len(untouched) != 1 || untouched[0] != "INBOX" {
		t.Errorf("the message past the refresh limit has labels %v, want its old INBOX", untouched)
	}
}

func labelsOf(t *testing.T, stored store, id int) []string {
	t.Helper()
	message, err := stored.loadMessage(fmt.Sprintf("%x", id))
	if err != nil {
		t.Fatal(err)
	}
	return message.LabelIDs
}

func TestASyncAfterForgetCreatesNothing(t *testing.T) {
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fake := &fakeGmail{token: "token", messages: []rawMessage{gmailMessage("a1", "a@shop.example", "kept", "body", nil, when)}}
	_, connector, config := syncedMailbox(t, fake)
	if err := forget(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config.Dir, config.Instance.String())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the sync after forget recreated the mailbox directory: %v", err)
	}
}
