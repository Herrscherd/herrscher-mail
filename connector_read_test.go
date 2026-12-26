package mail

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func syncedReadMailbox(t *testing.T) (*contracts.ConnectorInstance, contracts.ConnectorConfig) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("0a1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", "UNREAD"}, syncWhen()))
	fake.add(gmailMessage("0b2", "Ceo <ceo@bank.example>", "Virement", "Secret", []string{"INBOX"}, syncWhen().Add(-time.Hour)))
	fake.add(gmailMessage("0c3", "X <x@Sub.Bank.Example>", "Relevé", "Secret", []string{"INBOX"}, syncWhen().Add(-2*time.Hour)))
	fake.add(gmailMessage("0d4", "Friend <friend@mail.example>", "Plan", "On se voit", []string{"Label_1"}, syncWhen().Add(-3*time.Hour)))
	instance, connector, config := builtMailbox(t, fake)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	return instance, config
}

func TestAnExcludedMessageCannotBeReadEvenWhenItIsStored(t *testing.T) {
	instance, config := syncedReadMailbox(t)
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "0e5", From: "x@bank.example"}.Bounded()); err != nil {
		t.Fatal(err)
	}
	_, err = instance.Run(context.Background(), operationRead, contracts.OperationCall{
		Target: config.Instance, Values: map[string]string{paramID: "0e5"},
	})
	if !errors.Is(err, ErrNoMessage) {
		t.Fatalf("read of an excluded stored message = %v, want ErrNoMessage", err)
	}
}

func TestTheListingFiltersByLabelAndReadsABodyAndLabels(t *testing.T) {
	instance, config := syncedReadMailbox(t)
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{
		Target: config.Instance, Values: map[string]string{paramFolder: mailbox.FolderAll, paramLabel: "Projets"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, output.Data); len(got) != 1 || got[0].ID != "0d4" {
		t.Fatalf("listing by label Projets = %+v, want only 0d4", got)
	}
	output, err = instance.Run(context.Background(), operationRead, contracts.OperationCall{
		Target: config.Instance, Values: map[string]string{paramID: "0a1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	full := decoded[fullMessage](t, output.Data)
	if full.Body != "Il arrive demain" || !full.Unread || full.Labels[0] != "INBOX" {
		t.Fatalf("read of 0a1 = %+v, want its body, unread flag and label names", full)
	}
}

func TestAListingCutAtItsLimitSaysSo(t *testing.T) {
	fake := newFakeGmail()
	for index := range ListMessages + 1 {
		fake.add(gmailMessage(fmt.Sprintf("%x", 0x1000+index), "a@shop.example", "s", "b", []string{"INBOX"}, syncWhen()))
	}
	instance, connector, config := builtMailbox(t, fake)
	for range 3 {
		if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
			t.Fatal(err)
		}
	}
	output, err := instance.Run(context.Background(), operationLs, contracts.OperationCall{Target: config.Instance})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[[]summary](t, output.Data); len(got) != ListMessages {
		t.Fatalf("listing holds %d messages, want the limit of %d", len(got), ListMessages)
	}
}
