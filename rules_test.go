package mail

import (
	"context"
	"errors"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const ruleLimit = 50

func ruleFuture() time.Time {
	return time.Date(2099, 1, 1, 9, 0, 0, 0, time.UTC)
}

func ruleMailbox(t *testing.T) (*fakeGmail, *contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("n3", "Shop <a@shop.example>", "Colis ancien", "Ancien", []string{"INBOX"}, time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)))
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", "UNREAD"}, ruleFuture()))
	fake.add(gmailMessage("n2", "Friend <friend@mail.example>", "Plan", "On se voit", []string{"INBOX"}, ruleFuture()))
	instance, connector, config := builtMailbox(t, fake)
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	return fake, instance, connector, config
}

func setRule(instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, name, actions string, conditions map[string]string) error {
	values := map[string]string{paramRuleName: name, paramRuleActions: actions}
	maps.Copy(values, conditions)
	_, err := instance.Run(context.Background(), operationRuleSet, contracts.OperationCall{Target: config.Instance, Values: values})
	return err
}

func ruleCall(config contracts.ConnectorConfig, values map[string]string) contracts.OperationCall {
	return contracts.OperationCall{Target: config.Instance, Values: values}
}

func ruleSync(t *testing.T, connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail) {
	t.Helper()
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleAppliesItsActionsOnceToTheMatchingNewMessages(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star,label:Projets", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, mailbox.StarredLabel) || !slices.Contains(got, "Label_1") {
		t.Fatalf("remote labels of n1 = %v, want STARRED and Label_1", got)
	}
	if got := fake.labelsOf("n2"); slices.Contains(got, "Label_1") || slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n2 = %v, the rule does not match it", got)
	}
	sent := modifyCount(fake)
	ruleSync(t, connector, config, fake)
	if got := modifyCount(fake); got != sent {
		t.Errorf("a second pass sent %d more remote writes, want none: a rule applies once per message", got-sent)
	}
}

func TestRuleNeverAppliesToAMessageOlderThanItself(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n3"); slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of the message dated 2000 = %v, a rule created later never touches it", got)
	}
}

func TestRuleFailedRemoteWriteStaysPendingForTheNextPass(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "label:Projets", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = true
	if err := connector.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err == nil {
		t.Fatal("a refused remote write went unreported by the sync pass")
	}
	if got := fake.labelsOf("n1"); slices.Contains(got, "Label_1") {
		t.Fatalf("remote labels of n1 = %v after a refused write", got)
	}
	fake.modifyRefused = false
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, "Label_1") {
		t.Errorf("remote labels of n1 = %v, the pending rule was never applied", got)
	}
}

func TestRuleFirstRuleWinsOnContradictoryActions(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	conditions := map[string]string{paramQuery: "Colis"}
	if err := setRule(instance, config, "first", "star", conditions); err != nil {
		t.Fatal(err)
	}
	if err := setRule(instance, config, "second", "unstar", conditions); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n1 = %v, the first rule to star it lost to the second", got)
	}
}

func TestRuleMissingLabelIsSignalledWithoutStoppingTheOtherActions(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star,label:Projets", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	fake.labels = fake.labels[:2]
	ruleSync(t, connector, config, fake)
	if got := fake.labelsOf("n1"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of n1 = %v, the star was lost to the missing label", got)
	}
	output, err := instance.Run(context.Background(), operationRules, ruleCall(config, nil))
	if err != nil {
		t.Fatal(err)
	}
	rules := decoded[[]ruleView](t, output.Data)
	if len(rules) != 1 || !slices.Equal(rules[0].Missing, []string{"Projets"}) {
		t.Errorf("rules = %+v, want the missing label Projets signalled", rules)
	}
}

func TestRuleOperatorChangeMadeSinceThePlanKeepsItsChoice(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "Il arrive", []string{"INBOX"}, ruleFuture()))
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", LabelIDs: []string{"INBOX"}, Date: ruleFuture()}); err != nil {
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
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes for a message the operator changed, want none", got)
	}
	message, err := lib.Get("n1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(message.LabelIDs, mailbox.StarredLabel) || !slices.Contains(message.RulesSeen, "shop") {
		t.Errorf("local n1 = labels %v seen %v, want the operator state kept and the rule marked seen", message.LabelIDs, message.RulesSeen)
	}
}

func TestRuleBudgetSpentStopsWithoutAnyEffect(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "Il arrive", []string{"INBOX"}, ruleFuture()))
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", LabelIDs: []string{"INBOX"}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	client := newRemote(server.URL, server.Client(), fake.token, 0).WithBudget(0)
	sync, err := newGmailSync(lib, mailbox.Exclusions{}, client, newGuardTable(0).of(lib.Root()), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	verdict := mailbox.Verdict{Message: mailbox.Message{ID: "n1", Date: ruleFuture()}, Seen: []string{"shop"}, Matched: []string{"shop"}, Edit: mailbox.Change{Add: []string{"Label_1"}}}
	err = sync.rules.commitRules(context.Background(), []mailbox.Verdict{verdict}, 0)
	if !errors.Is(err, gmail.ErrBudgetSpent) {
		t.Fatalf("commit with a spent budget = %v, want ErrBudgetSpent", err)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("%d remote writes with a spent budget, want none", got)
	}
	message, err := lib.Get("n1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(message.RulesSeen, "shop") {
		t.Errorf("the rule was marked seen although nothing was applied: %v", message.RulesSeen)
	}
	sync.rules.writer = newRemote(server.URL, server.Client(), fake.token, 0)
	if err = sync.rules.commitRules(context.Background(), []mailbox.Verdict{verdict}, 0); err != nil {
		t.Fatal(err)
	}
	message, err = lib.Get("n1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.LabelIDs, "Label_1") || !slices.Contains(message.RulesSeen, "shop") {
		t.Errorf("local n1 = labels %v seen %v after the next pass", message.LabelIDs, message.RulesSeen)
	}
}

func TestRuleExcludedMessageIsNeverPlanned(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", From: "bank@bank.example", Subject: "Colis", Domains: []string{"bank.example"}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	stored := []mailbox.Rule{{Name: "shop", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Colis"}, Actions: []string{"star"}}}
	sync := &rulesPass{library: lib, exclusions: mustExclude(t, "bank.example")}
	verdicts, err := sync.planRules(stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(verdicts) != 0 {
		t.Errorf("planned %d verdicts for an excluded message, want none", len(verdicts))
	}
}

func TestRuleCarriedAcrossARefetch(t *testing.T) {
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", RulesSeen: []string{"shop"}, RulesMatched: []string{"shop"}}); err != nil {
		t.Fatal(err)
	}
	refetched, carryErr := carryRules(mailbox.Message{ID: "n1", Subject: "Colis"}, lib)
	if carryErr != nil {
		t.Fatal(carryErr)
	}
	if !slices.Equal(refetched.RulesSeen, []string{"shop"}) || !slices.Equal(refetched.RulesMatched, []string{"shop"}) {
		t.Errorf("refetched message seen %v matched %v, want the rules it already took", refetched.RulesSeen, refetched.RulesMatched)
	}
}

func TestRuleSetRefusesAnUnreadableFileAndKeepsItAsItIs(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	path := filepath.Join(config.Dir, config.Instance.String(), "rules.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"})
	if !errors.Is(err, ErrRulesUnreadable) {
		t.Fatalf("rule-set over an unreadable file = %v, want ErrRulesUnreadable", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "{not json" {
		t.Errorf("the unreadable rules file was replaced by %q", raw)
	}
}

func TestRuleCountAndActionsAreBounded(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	conditions := map[string]string{paramQuery: "Colis"}
	for index := range ruleLimit {
		if err := setRule(instance, config, "r"+string(rune('a'+index/26))+string(rune('a'+index%26)), "star", conditions); err != nil {
			t.Fatal(err)
		}
	}
	if err := setRule(instance, config, "overflow", "star", conditions); !errors.Is(err, ErrTooManyRules) {
		t.Errorf("rule number %d = %v, want ErrTooManyRules", ruleLimit+1, err)
	}
	if err := setRule(instance, config, "ra", "star,unstar,read,unread,archive,trash", conditions); !errors.Is(err, ErrTooManyRuleActions) {
		t.Errorf("six actions = %v, want ErrTooManyRuleActions", err)
	}
}

func TestRuleSetRefusesAnUnknownLabelAndABadAction(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	conditions := map[string]string{paramQuery: "Colis"}
	if err := setRule(instance, config, "shop", "label:Nope", conditions); !errors.Is(err, ErrUnknownLabel) {
		t.Errorf("unknown label = %v, want ErrUnknownLabel", err)
	}
	if err := setRule(instance, config, "shop", "spam", conditions); !errors.Is(err, ErrBadRuleAction) {
		t.Errorf("action spam = %v, want ErrBadRuleAction", err)
	}
}

func TestRuleTestListsTheMatchesWithoutWritingThenRemoveForgetsIt(t *testing.T) {
	fake, instance, _, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "label:Projets", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	output, err := instance.Run(context.Background(), operationRuleTest, ruleCall(config, map[string]string{paramRuleName: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	hits := decoded[[]searchHit](t, output.Data)
	if !slices.ContainsFunc(hits, func(hit searchHit) bool { return hit.ID == "n1" }) {
		t.Errorf("rule-test hits %v, want n1 among them", hits)
	}
	if got := modifyCount(fake); got != 0 {
		t.Errorf("rule-test sent %d remote writes, want none", got)
	}
	if _, err = instance.Run(context.Background(), operationRuleRemove, ruleCall(config, map[string]string{paramRuleName: "shop"})); err != nil {
		t.Fatal(err)
	}
	_, err = instance.Run(context.Background(), operationRuleTest, ruleCall(config, map[string]string{paramRuleName: "shop"}))
	if !errors.Is(err, ErrRuleNotFound) {
		t.Errorf("rule-test after rule-remove = %v, want ErrRuleNotFound", err)
	}
}

func TestRuleLsGroupListsOnlyTheMatchesOfThatRule(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	output, err := instance.Run(context.Background(), operationLs, ruleCall(config, map[string]string{paramGroup: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	items := decoded[[]summary](t, output.Data)
	if len(items) != 1 || items[0].ID != "n1" {
		t.Errorf("ls group shop lists %d messages, want only n1", len(items))
	}
}
