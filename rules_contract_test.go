package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestRuleMoveKeepsTheFirstDestinationInEitherOrder(t *testing.T) {
	orders := []struct {
		name      string
		first     string
		second    string
		wantTrash bool
	}{
		{name: "archive first", first: "archive", second: "trash,star", wantTrash: false},
		{name: "trash first", first: "trash", second: "archive,star", wantTrash: true},
	}
	for _, order := range orders {
		t.Run(order.name, func(t *testing.T) {
			fake, instance, connector, config := ruleMailbox(t)
			conditions := map[string]string{paramQuery: "Colis"}
			if err := setRule(instance, config, "first", order.first, conditions); err != nil {
				t.Fatal(err)
			}
			if err := setRule(instance, config, "second", order.second, conditions); err != nil {
				t.Fatal(err)
			}
			ruleSync(t, connector, config, fake)
			got := fake.labelsOf("n1")
			if slices.Contains(got, mailbox.TrashLabel) != order.wantTrash {
				t.Errorf("remote labels of n1 = %v, TRASH present should be %v", got, order.wantTrash)
			}
			if slices.Contains(got, mailbox.InboxLabel) || !slices.Contains(got, mailbox.StarredLabel) {
				t.Errorf("remote labels of n1 = %v, want INBOX removed and the star of the second rule kept", got)
			}
		})
	}
}

func TestRuleRefusesSystemLabelsAtCreation(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	fake.labels = append(fake.labels, mailbox.Label{ID: mailbox.SpamLabel, Name: mailbox.SpamLabel, Type: "system"}, mailbox.Label{ID: mailbox.TrashLabel, Name: mailbox.TrashLabel, Type: "system"})
	ruleSync(t, connector, config, fake)
	conditions := map[string]string{paramQuery: "Colis"}
	for _, action := range []string{"label:SPAM", "label:TRASH", "label:INBOX", "unlabel:INBOX"} {
		if err := setRule(instance, config, "shop", action, conditions); !errors.Is(err, ErrRuleSystemLabel) {
			t.Errorf("rule action %s = %v, want ErrRuleSystemLabel", action, err)
		}
	}
}

func TestRuleOnlyEvaluatesArrivedMessages(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	when := ruleFuture()
	fake.add(gmailMessage("d1", "Me <me@mail.example>", "Envoi brouillon", "x", []string{mailbox.DraftLabel}, when))
	fake.add(gmailMessage("s1", "Me <me@mail.example>", "Envoi envoyé", "x", []string{mailbox.SentLabel}, when))
	fake.add(gmailMessage("s2", "Me <me@mail.example>", "Envoi à moi", "x", []string{mailbox.SentLabel, mailbox.InboxLabel}, when))
	fake.add(gmailMessage("p1", "Pub <p@ads.example>", "Envoi spam", "x", []string{mailbox.SpamLabel}, when))
	fake.add(gmailMessage("t1", "Pub <p@ads.example>", "Envoi corbeille", "x", []string{mailbox.TrashLabel}, when))
	if err := setRule(instance, config, "envoi", "star", map[string]string{paramQuery: "Envoi"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	for _, id := range []string{"d1", "s1", "p1", "t1"} {
		if got := fake.labelsOf(id); slices.Contains(got, mailbox.StarredLabel) {
			t.Errorf("remote labels of %s = %v, a rule never acts on a message that did not arrive", id, got)
		}
	}
	if got := fake.labelsOf("s2"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of s2 = %v, a message sent to oneself arrived and the rule must apply", got)
	}
}

func TestRuleDeletedRuleLeavesNoMarkForANewRuleOfTheSameName(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	conditions := map[string]string{paramQuery: "Colis"}
	if err := setRule(instance, config, "shop", "star", conditions); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if _, err := instance.Run(context.Background(), operationRuleRemove, ruleCall(config, map[string]string{paramRuleName: "shop"})); err != nil {
		t.Fatal(err)
	}
	if err := setRule(instance, config, "shop", "label:Projets", conditions); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, "Label_1") {
		t.Errorf("remote labels of n1 = %v, the new rule named shop never applied: the removed rule left its mark", got)
	}
}

func TestLsGroupOfAnUnknownRuleIsRefused(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	_, err := instance.Run(context.Background(), operationLs, ruleCall(config, map[string]string{paramGroup: "absent"}))
	if !errors.Is(err, ErrRuleNotFound) {
		t.Errorf("ls of an unknown group = %v, want ErrRuleNotFound", err)
	}
}

func TestRuleWithoutConditionIsRefused(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	if err := setRule(instance, config, "vide", "trash", nil); !errors.Is(err, ErrEmptySearch) {
		t.Errorf("rule without condition = %v, want ErrEmptySearch", err)
	}
	if err := setRule(instance, config, "vide", "trash", map[string]string{paramQuery: ""}); !errors.Is(err, ErrEmptySearch) {
		t.Errorf("rule with an empty condition = %v, want ErrEmptySearch", err)
	}
}

func TestRuleSetOnAnExistingRuleKeepsItsPlace(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	if err := setRule(instance, config, "one", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	if err := setRule(instance, config, "two", "label:Projets", map[string]string{paramQuery: "Plan"}); err != nil {
		t.Fatal(err)
	}
	if err := setRule(instance, config, "one", "unstar", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationRules, ruleCall(config, nil))
	if err != nil {
		t.Fatal(err)
	}
	rules := decoded[[]ruleView](t, output.Data)
	names := make([]string, 0, len(rules))
	for index := range rules {
		names = append(names, rules[index].Name)
	}
	if !slices.Equal(names, []string{"one", "two"}) || !slices.Equal(rules[0].Actions, []string{"unstar"}) {
		t.Errorf("rules = %v with %v, want one then two, and one now unstar", names, rules[0].Actions)
	}
}

func TestExcludedMessageIsNeitherAppliedNorFoundByRuleTest(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("b1", "Banque <x@bank.example>", "Colis banque", "x", []string{"INBOX"}, ruleFuture()))
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, ruleFuture()))
	instance, connector, config := builtMailbox(t, fake)
	ruleSync(t, connector, config, fake)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("b1"); slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of the excluded message = %v, a rule must not act on it", got)
	}
	if got := fake.labelsOf("n1"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n1 = %v, the rule must apply to the kept message", got)
	}
	output, err := instance.Run(context.Background(), operationRuleTest, ruleCall(config, map[string]string{paramRuleName: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	hits := decoded[[]searchHit](t, output.Data)
	if slices.ContainsFunc(hits, func(hit searchHit) bool { return hit.ID == "b1" }) {
		t.Errorf("rule-test hits %v include the excluded message b1", hits)
	}
}

func TestRuleIsNotReplayedWhenTheStoredCopyIsIllegible(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if !slices.Contains(fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the rule did not star n1 on the first pass")
	}
	fake.mu.Lock()
	remote := fake.messages["n1"]
	remote.LabelIDs = slices.DeleteFunc(slices.Clone(remote.LabelIDs), func(labelID string) bool { return labelID == mailbox.StarredLabel })
	fake.messages["n1"] = remote
	fake.mu.Unlock()
	path := filepath.Join(config.Dir, config.Instance.String(), storedMessagesDir, "n1.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Get("n1"); err != nil {
		t.Fatalf("the illegible copy of n1 was not fetched again: %v", err)
	}
	if got := fake.labelsOf("n1"); slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n1 = %v, the rule was replayed on a message the operator changed", got)
	}
}

func TestRuleCarriedWhenTheStoredCopyIsIllegibleKeepsNoReplay(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.SaveRules([]mailbox.Rule{{Name: "shop", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Colis"}, Actions: []string{"star"}}}); err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(lib.Root(), storedMessagesDir, "n1.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	refetched, err := carryRules(mailbox.Message{ID: "n1", Subject: "Colis", Date: ruleFuture()}, lib)
	if err != nil {
		t.Fatal(err)
	}
	if !refetched.RulesClosed {
		t.Error("an illegible copy refetched is not closed: a rule would replay on a message the operator changed")
	}
}

func TestRuleIsNotReplayedAfterEviction(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.SaveRules([]mailbox.Rule{{Name: "shop", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Colis"}, Actions: []string{"star"}}}); err != nil {
		t.Fatal(err)
	}
	oldDate := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)
	if err = lib.Put(mailbox.Message{ID: "old", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: oldDate}); err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "recent", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	if err = lib.evict(1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = lib.Get("old"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("old message after eviction = %v, want ErrNoMessage", err)
	}
	refetched, err := carryRules(mailbox.Message{ID: "old", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: oldDate}, lib)
	if err != nil {
		t.Fatal(err)
	}
	if !refetched.RulesClosed {
		t.Error("an evicted message refetched is not closed: it must not replay")
	}
	fresh, err := carryRules(mailbox.Message{ID: "later", Subject: "Colis", Date: ruleFuture()}, lib)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.RulesClosed {
		t.Error("a message dated after the eviction is closed, the rules must apply to it")
	}
}

func TestRuleBrokenStoredMessageDoesNotBlockTheOthers(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n2", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(lib.Root(), storedMessagesDir, "n1.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	stored := []mailbox.Rule{{Name: "shop", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Colis"}, Actions: []string{"star"}}}
	sync := &rulesPass{library: lib}
	verdicts, err := sync.planRules(stored, nil)
	if err == nil {
		t.Error("the illegible stored message went unreported")
	}
	if len(verdicts) != 1 || verdicts[0].Message.ID != "n2" {
		t.Fatalf("verdicts = %+v, want the rule planned for n2 despite n1", verdicts)
	}
}

func TestRuleRefusedBatchDoesNotStopTheOthers(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "Label_1", Name: "Projets", Type: "user"}}
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "x", []string{mailbox.InboxLabel}, ruleFuture()))
	fake.add(gmailMessage("n2", "Shop <a@shop.example>", "Colis", "x", []string{mailbox.InboxLabel}, ruleFuture()))
	server := httptest.NewServer(refuseFirstBatch(fake))
	t.Cleanup(server.Close)
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"n1", "n2"} {
		if err = lib.Put(mailbox.Message{ID: id, LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
			t.Fatal(err)
		}
	}
	guard := newGuardTable(0).of(lib.Root())
	client := newRemote(server.URL, server.Client(), fake.token, 0)
	sync, err := newGmailSync(lib, mailbox.Exclusions{}, client, guard, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	verdicts := []mailbox.Verdict{
		{Message: mailbox.Message{ID: "n1", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{"Label_1"}}},
		{Message: mailbox.Message{ID: "n2", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{mailbox.StarredLabel}}},
	}
	if err = sync.rules.commitRules(context.Background(), verdicts, guard.now()); err == nil {
		t.Error("the refused batch went unreported")
	}
	if got := fake.labelsOf("n2"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n2 = %v, the batch after a refused one must still apply", got)
	}
	message, err := lib.Get("n2")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.RulesSeen, "shop") {
		t.Errorf("n2 seen %v, want the applied rule marked", message.RulesSeen)
	}
	refused, err := lib.Get("n1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(refused.RulesSeen, "shop") {
		t.Errorf("n1 seen %v after its refused write, want it still pending", refused.RulesSeen)
	}
}

func refuseFirstBatch(fake *fakeGmail) http.Handler {
	refused := false
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !refused && strings.HasSuffix(request.URL.Path, pathBatchModify) {
			refused = true
			http.Error(writer, "refused", http.StatusBadRequest)
			return
		}
		fake.ServeHTTP(writer, request)
	})
}

func ruleCommitFixture(t *testing.T) (*library, *mailboxGuard, []mailbox.Verdict) {
	t.Helper()
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"n1", "n2"} {
		if err = lib.Put(mailbox.Message{ID: id, From: "shop@shop.example", Subject: "Colis", Date: ruleFuture()}); err != nil {
			t.Fatal(err)
		}
	}
	verdicts := []mailbox.Verdict{
		{Message: mailbox.Message{ID: "n1", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{"Label_1"}}},
		{Message: mailbox.Message{ID: "n2", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{mailbox.StarredLabel}}},
	}
	return lib, newGuardTable(0).of(t.TempDir()), verdicts
}

func TestRuleStopsOnlyOnServiceAndBudgetErrors(t *testing.T) {
	cases := []struct {
		name      string
		cancelled bool
		err       error
		batches   int
	}{
		{name: "refused write goes on", err: &apiError{code: http.StatusBadRequest}, batches: 2},
		{name: "other error goes on", err: errors.New("unknown"), batches: 2},
		{name: "rate limit stops", err: &apiError{code: http.StatusTooManyRequests}, batches: 1},
		{name: "forbidden stops", err: &apiError{code: http.StatusForbidden}, batches: 1},
		{name: "forbidden connector stops", err: contracts.ErrConnectorForbidden, batches: 1},
		{name: "server error stops", err: &apiError{code: http.StatusInternalServerError}, batches: 1},
		{name: "spent budget stops", err: gmail.ErrBudgetSpent, batches: 1},
		{name: "expired sign-in stops", err: ErrSignInExpired, batches: 1},
		{name: "cancelled context stops", cancelled: true, err: &apiError{code: http.StatusBadRequest}, batches: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lib, guard, verdicts := ruleCommitFixture(t)
			writer := &recordingLabelWriter{outcomes: []error{tc.err}}
			rules := &rulesPass{library: lib, guard: guard, writer: writer}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			if err := rules.commitRules(ctx, verdicts, guard.now()); !errors.Is(err, tc.err) {
				t.Errorf("commit error = %v, want %v", err, tc.err)
			}
			if writer.calls != tc.batches {
				t.Errorf("batches sent = %d, want %d", writer.calls, tc.batches)
			}
		})
	}
}

func TestRuleAppliesDuringAnImportInProgress(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "INBOX", Name: "INBOX", Type: "system"}}
	for index := range 600 {
		fake.add(gmailMessage(fmt.Sprintf("c%03d", index), "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture().Add(time.Duration(index)*time.Minute)))
	}
	instance, connector, config := builtMailbox(t, fake)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	passLoggingFailure(t, connector, config, fake)
	if got := len(storedIDs(t, config)); got >= 600 {
		t.Fatalf("the first pass stored %d messages, the import was meant to outlast its budget", got)
	}
	for range 3 {
		before := storedIDs(t, config)
		passLoggingFailure(t, connector, config, fake)
		for _, id := range before {
			if got := fake.labelsOf(id); !slices.Contains(got, mailbox.StarredLabel) {
				t.Fatalf("message %s stored before the pass has labels %v: the rule did not run during the import", id, got)
			}
		}
	}
}

func TestRuleOperatorChangeKeepsTheGroupWithoutItsAction(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture()))
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	guard := newGuardTable(0).of(lib.Root())
	client := newRemote(server.URL, server.Client(), fake.token, 0)
	sync, err := newGmailSync(lib, mailbox.Exclusions{}, client, guard, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	observed := guard.now()
	if err = guard.mutate([]string{"n1"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	verdict := mailbox.Verdict{Message: mailbox.Message{ID: "n1", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{mailbox.StarredLabel}}}
	if err = sync.rules.commitRules(context.Background(), []mailbox.Verdict{verdict}, observed); err != nil {
		t.Fatal(err)
	}
	message, err := lib.Get("n1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.RulesMatched, "shop") {
		t.Errorf("operator-changed n1 matched %v, want shop kept for the group", message.RulesMatched)
	}
	if slices.Contains(fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Error("operator-changed n1 was starred remotely")
	}
	if slices.Contains(message.LabelIDs, mailbox.StarredLabel) {
		t.Error("operator-changed n1 was starred locally")
	}
}

func TestRuleCarriedAcrossEvictionNeedsOnlyTheHorizon(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	horizon, err := lib.Horizon()
	if err != nil {
		t.Fatal(err)
	}
	if !horizon.IsZero() {
		t.Fatalf("a new library has horizon %v, want none", horizon)
	}
	if err = lib.RaiseHorizon(ruleFuture()); err != nil {
		t.Fatal(err)
	}
	if err = lib.RaiseHorizon(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	horizon, err = lib.Horizon()
	if err != nil {
		t.Fatal(err)
	}
	if !horizon.Equal(ruleFuture()) {
		t.Errorf("horizon = %v, want the latest date raised", horizon)
	}
}
