package mail

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestRuleErrorSurvivesAnImportInProgress(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "INBOX", Name: "INBOX", Type: "system"}, {ID: "Label_1", Name: "Projets", Type: "user"}}
	for index := range 600 {
		fake.add(gmailMessage(fmt.Sprintf("c%03d", index), "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture().Add(time.Duration(index)*time.Minute)))
	}
	instance, connector, config := builtMailbox(t, fake)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	corruptFile(t, config, "rules.json")
	err := syncOnce(connector, config, fake)
	if !errors.Is(err, ErrRulesUnreadable) {
		t.Fatalf("sync during an import returned %v, want the unreadable rules file reported", err)
	}
}

func TestCorruptRulesFileDoesNotBlockArrival(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	corruptFile(t, config, "rules.json")
	fake.add(gmailMessage("m9", "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture()))
	err := syncOnce(connector, config, fake)
	if !errors.Is(err, ErrRulesUnreadable) {
		t.Errorf("sync returned %v, want the unreadable rules file reported", err)
	}
	if !slices.Contains(storedIDs(t, config), "m9") {
		t.Error("a message did not arrive because the rules file is unreadable")
	}
}

func TestCorruptHorizonClosesArrivingMessagesAndIsReported(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	corruptFile(t, config, storedHorizonFile)
	fake.add(gmailMessage("m9", "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture()))
	err := syncOnce(connector, config, fake)
	if !errors.Is(err, ErrHorizonUnreadable) || errors.Is(err, disk.ErrCorrupt) {
		t.Errorf("sync with an unreadable horizon while the box has rules = %v, want only ErrHorizonUnreadable", err)
	}
	if !slices.Contains(storedIDs(t, config), "m9") {
		t.Fatal("a message did not arrive because the horizon file is unreadable")
	}
	if got := fake.labelsOf("m9"); slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of m9 = %v, an arriving message with an unreadable horizon is closed, no rule replays", got)
	}
	if !storedMessage(t, config, "m9").RulesClosed {
		t.Error("m9 arrived with its rules open although the horizon is unreadable, a later repair would replay rules on it")
	}
}

func TestCorruptHorizonWithoutRulesIsSilent(t *testing.T) {
	fake, _, connector, config := ruleMailbox(t)
	corruptFile(t, config, storedHorizonFile)
	fake.add(gmailMessage("m9", "Friend <friend@mail.example>", "Plan", "On se voit", []string{mailbox.InboxLabel}, ruleFuture()))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Errorf("sync of a box without rules reported %v", err)
	}
	if !slices.Contains(storedIDs(t, config), "m9") {
		t.Error("a message did not arrive because the horizon file is unreadable")
	}
}

func TestEvictionWritesTheHorizonBeforeRemoving(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old1", "old2", "recent"} {
		if err = lib.Put(mailbox.Message{ID: id, Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: time.Date(2010, 1, 1, 0, 0, len(id), 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.MkdirAll(filepath.Join(lib.Root(), storedHorizonFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = lib.evict(1, nil); err == nil {
		t.Fatal("eviction with an unwritable horizon reported no error")
	}
	if got := len(lib.List()); got != 3 {
		t.Errorf("%d messages left after a failed horizon write, want all 3 kept", got)
	}
}

func TestEvictionBehindACorruptHorizonIsRefusedAndKeepsEveryMessage(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2"} {
		if err = lib.Put(mailbox.Message{ID: id, Date: ruleFuture()}); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(lib.Root(), storedHorizonFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = lib.evict(1, nil); !errors.Is(err, ErrHorizonUnreadable) || errors.Is(err, disk.ErrCorrupt) {
		t.Errorf("eviction = %v, want only ErrHorizonUnreadable", err)
	}
	if got := len(lib.List()); got != 2 {
		t.Errorf("%d messages left, want both kept", got)
	}
}

func TestWithoutBudgetSpentKeepsOtherErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{name: "budget alone is silent", err: gmail.ErrBudgetSpent},
		{name: "wrapped budget is silent", err: fmt.Errorf("list: %w", gmail.ErrBudgetSpent)},
		{name: "budget joined with a rules failure keeps the failure", err: errors.Join(gmail.ErrBudgetSpent, ErrRulesUnreadable), want: ErrRulesUnreadable},
		{name: "nested join keeps the failure", err: errors.Join(errors.Join(ErrRulesUnreadable, gmail.ErrBudgetSpent), disk.ErrCorrupt), want: disk.ErrCorrupt},
		{name: "wrapped join keeps the failure", err: fmt.Errorf("pass: %w", errors.Join(gmail.ErrBudgetSpent, ErrRulesUnreadable)), want: ErrRulesUnreadable},
		{name: "other error is kept", err: disk.ErrCorrupt, want: disk.ErrCorrupt},
	}
	for _, tc := range cases {
		got := withoutBudgetSpent(tc.err)
		if tc.want == nil {
			if got != nil {
				t.Errorf("%s: withoutBudgetSpent = %v, want nil", tc.name, got)
			}
			continue
		}
		if !errors.Is(got, tc.want) || errors.Is(got, gmail.ErrBudgetSpent) {
			t.Errorf("%s: withoutBudgetSpent = %v, want %v and no budget", tc.name, got, tc.want)
		}
	}
}

func TestRuleSetDocumentedExample(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	_, err := instance.Run(context.Background(), operationRuleSet, ruleCall(config, map[string]string{"name": "shop", "query": "Colis", "actions": "star"}))
	if err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n1 = %v, the documented rule-set call must star it", got)
	}
}

func corruptFile(t *testing.T, config contracts.ConnectorConfig, name string) {
	t.Helper()
	path := filepath.Join(config.Dir, config.Instance.String(), name)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}
