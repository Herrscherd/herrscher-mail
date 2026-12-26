package mail

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type gatedGmail struct {
	fake              *fakeGmail
	local             *faults
	refusal           string
	mu                sync.Mutex
	before            func(*http.Request) int
	after             func(*http.Request)
	batches           atomic.Int32
	refused           atomic.Bool
	readsAfterRefusal atomic.Int32
}

func (g *gatedGmail) arm(before func(*http.Request) int, after func(*http.Request)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.before, g.after = before, after
}

func (g *gatedGmail) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	before, after := g.before, g.after
	g.mu.Unlock()
	if isBatchRequest(r) {
		g.batches.Add(1)
	} else if g.refused.Load() {
		g.readsAfterRefusal.Add(1)
	}
	if before != nil {
		if status := before(r); status != 0 {
			http.Error(w, g.refusal, status)
			return
		}
	}
	g.fake.ServeHTTP(w, r)
	if after != nil {
		after(r)
	}
}

func isBatchRequest(r *http.Request) bool {
	return strings.HasSuffix(r.URL.Path, pathBatchModify)
}

func gatedMailbox(t *testing.T, gate *gatedGmail) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	server := httptest.NewServer(gate)
	t.Cleanup(server.Close)
	gate.local = &faults{}
	connector := newConnectorWith(gate.local.files(), time.Now, server.Client(), server.Client(), server.URL+"/users/me", time.Millisecond, 0)
	config := contracts.ConnectorConfig{
		Instance: mustName(t), Kind: kindGmail, Dir: t.TempDir(),
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}},
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: gate.fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance, connector, config
}

func seedRuleMessages(fake *fakeGmail) {
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("n1", "Shop <a@shop.example>", "Colis", "Il arrive demain", []string{"INBOX", "UNREAD"}, ruleFuture()))
	fake.add(gmailMessage("n2", "Friend <friend@mail.example>", "Plan", "On se voit", []string{"INBOX"}, ruleFuture()))
}

func gatedRuleMailbox(t *testing.T, gate *gatedGmail) (*contracts.ConnectorInstance, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	seedRuleMessages(gate.fake)
	instance, connector, config := gatedMailbox(t, gate)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	return instance, connector, config
}

func messageWrites(config contracts.ConnectorConfig) func(op, path string) bool {
	dir := filepath.Join(config.Dir, config.Instance.String(), storedMessagesDir)
	return func(op, path string) bool {
		return op == "write" && filepath.Dir(path) == dir
	}
}

func refusingBatch(gate *gatedGmail, number int32, status int) func(*http.Request) int {
	return func(r *http.Request) int {
		if !isBatchRequest(r) || gate.batches.Load() != number {
			return 0
		}
		gate.refused.Store(true)
		return status
	}
}

func TestRuleRetriesAfterARefusedBatch(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.arm(refusingBatch(gate, 1, http.StatusBadRequest), nil)
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a refused batch left no error in the pass")
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the refused batch starred n1 remotely")
	}
	if message := storedMessage(t, config, "n1"); len(message.RulesSeen) != 0 || len(message.RulesMatched) != 0 {
		t.Fatalf("after a refused batch n1 keeps marks seen %v matched %v, want them removed for the next pass", message.RulesSeen, message.RulesMatched)
	}
	gate.arm(nil, nil)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the next pass did not star n1 remotely")
	}
	if message := storedMessage(t, config, "n1"); !message.Starred {
		t.Fatal("the next pass did not star n1 locally")
	}
}

func TestRuleKeepsItsMarkWhenTheRefusalCannotBeUndone(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.arm(func(r *http.Request) int {
		if !isBatchRequest(r) {
			return 0
		}
		gate.local.fail(messageWrites(config))
		return http.StatusBadRequest
	}, nil)
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a refused batch left no error in the pass")
	}
	gate.local.clear()
	gate.arm(nil, nil)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	if got := gate.batches.Load(); got != 1 {
		t.Fatalf("%d batch requests across two passes, want 1: the kept mark must stop the replay", got)
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the rule replayed on n1 after its mark could not be removed")
	}
	if message := storedMessage(t, config, "n1"); !slices.Contains(message.RulesSeen, "shop") {
		t.Fatalf("n1 keeps marks %v, want shop kept", message.RulesSeen)
	}
}

func TestRuleDoesNotReplayAfterALocalWriteFailure(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.arm(nil, func(r *http.Request) {
		if isBatchRequest(r) {
			gate.local.fail(messageWrites(config))
		}
	})
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a local write failure left no error in the pass")
	}
	gate.local.clear()
	if !slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the batch did not reach Gmail before the local failure")
	}
	gate.fake.relabel("n1", []string{mailbox.InboxLabel})
	gate.arm(nil, nil)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	if got := gate.batches.Load(); got != 1 {
		t.Fatalf("%d batch requests, want 1: a message marked before its batch is not sent again", got)
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the next pass replayed the star after the operator removed it")
	}
}

func TestRuleSendsNothingWhenTheMarkCannotBeWritten(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.local.fail(messageWrites(config))
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a pass whose messages cannot be written left no error")
	}
	if got := gate.batches.Load(); got != 0 {
		t.Fatalf("%d batch requests with no mark written, want none", got)
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("n1 was starred remotely without its mark")
	}
}

func TestRuleOperatorEditWaitsForTheRulesPass(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	operatorCall := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: "n1", paramTo: choiceUnstarred})
	var operatorErr error
	finished := make(chan struct{})
	gate.arm(func(r *http.Request) int {
		if isBatchRequest(r) && gate.batches.Load() == 1 {
			go func() {
				_, operatorErr = instance.Run(context.Background(), operationMark, operatorCall)
				close(finished)
			}()
			select {
			case <-finished:
				t.Error("the operator edit finished while the rules pass held the mailbox")
			case <-time.After(100 * time.Millisecond):
			}
		}
		return 0
	}, nil)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the operator edit never ran after the rules pass")
	}
	if operatorErr != nil {
		t.Fatal(operatorErr)
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the operator's unstar lost to the rule remotely")
	}
	if message := storedMessage(t, config, "n1"); message.Starred {
		t.Fatal("the operator's unstar lost to the rule locally")
	}
}

func directRuleSync(t *testing.T, gate *gatedGmail) error {
	t.Helper()
	seedRuleMessages(gate.fake)
	server := httptest.NewServer(gate)
	t.Cleanup(server.Close)
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rules := []mailbox.Rule{
		{Name: "shop", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Colis"}, Actions: []string{"star"}},
		{Name: "friend", Created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), Conditions: map[string]string{paramQuery: "Plan"}, Actions: []string{"label:Projets"}},
	}
	if err = lib.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n1", Subject: "Colis", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	if err = lib.Put(mailbox.Message{ID: "n2", Subject: "Plan", LabelIDs: []string{mailbox.InboxLabel}, Date: ruleFuture()}); err != nil {
		t.Fatal(err)
	}
	guard := newGuardTable(0).of(lib.Root())
	client := gmailClient{base: server.URL, http: server.Client(), token: gate.fake.token}
	syncer, err := newGmailSync(lib, mailbox.Exclusions{}, client, guard, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return syncer.run(context.Background())
}

func TestPassStopsAfterAThrottledRule(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	gate.arm(func(r *http.Request) int {
		if !isBatchRequest(r) {
			return 0
		}
		if gate.batches.Load() == 1 {
			return http.StatusBadRequest
		}
		gate.refused.Store(true)
		return http.StatusTooManyRequests
	}, nil)
	if err := directRuleSync(t, gate); err == nil {
		t.Fatal("two refused batches left no error in the pass")
	}
	if got := gate.readsAfterRefusal.Load(); got != 0 {
		t.Fatalf("the pass sent %d reads after a rate limit on a rule batch, want the pass to stop", got)
	}
}

func TestQuotaForbiddenRuleBatchStopsOnlyTheRules(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail(), refusal: `{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`}
	gate.arm(func(r *http.Request) int {
		if !isBatchRequest(r) {
			return 0
		}
		gate.refused.Store(true)
		return http.StatusForbidden
	}, nil)
	if err := directRuleSync(t, gate); err == nil {
		t.Fatal("a batch refused for its quota left no error in the pass")
	}
	if got := gate.batches.Load(); got != maxAttempts {
		t.Fatalf("%d batch requests, want the %d attempts of the first batch and none of the second", got, maxAttempts)
	}
	if got := gate.readsAfterRefusal.Load(); got == 0 {
		t.Fatal("the pass sent no read after a rule batch refused for its quota, want the reads to keep running")
	}
}

func TestRuleBatchOfUnknownOutcomeIsNotReplayedAndWarnsTheOperator(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.arm(func(r *http.Request) int {
		if !isBatchRequest(r) {
			return 0
		}
		gate.fake.relabel("n1", []string{mailbox.InboxLabel, mailbox.StarredLabel})
		return http.StatusInternalServerError
	}, nil)
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a batch whose outcome is unknown left no error in the pass")
	}
	sent := gate.batches.Load()
	gate.fake.relabel("n1", []string{mailbox.InboxLabel})
	gate.arm(nil, nil)
	if err := syncOnce(connector, config, gate.fake); err != nil {
		t.Fatal(err)
	}
	if got := gate.batches.Load(); got != sent {
		t.Fatalf("the next pass sent %d more batches, want a batch of unknown outcome never replayed", got-sent)
	}
	if slices.Contains(gate.fake.labelsOf("n1"), mailbox.StarredLabel) {
		t.Fatal("the next pass restored the star the operator removed")
	}
	notices := pendingNotices(t, connector, config)
	if len(notices) != 1 || notices[0].Key != keyNoticeRules {
		t.Fatalf("notices = %+v, want one that reports the uncertain rules", notices)
	}
	if got := fmt.Sprint(notices[0].Params[paramNoticeRules], notices[0].Params[paramNoticeCount], notices[0].Params[paramNoticeID]); got != fmt.Sprint("shop", 1, "n1") {
		t.Errorf("notice parameters = %q, want the rule, the count and the message", got)
	}
}

func TestRuleKnownRefusalRaisesNoNotice(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	instance, connector, config := gatedRuleMailbox(t, gate)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	gate.arm(refusingBatch(gate, 1, http.StatusBadRequest), nil)
	if err := syncOnce(connector, config, gate.fake); err == nil {
		t.Fatal("a refused batch left no error in the pass")
	}
	if notices := pendingNotices(t, connector, config); len(notices) != 0 {
		t.Errorf("notices = %+v after a refusal that the next pass retries, want none", notices)
	}
}

func TestForbiddenRuleBatchStopsOnlyTheRules(t *testing.T) {
	gate := &gatedGmail{fake: newFakeGmail()}
	gate.arm(refusingBatch(gate, 1, http.StatusForbidden), nil)
	if err := directRuleSync(t, gate); err == nil {
		t.Fatal("a forbidden batch left no error in the pass")
	}
	if got := gate.batches.Load(); got != 1 {
		t.Fatalf("%d batch requests after a forbidden answer, want the rules to stop at one", got)
	}
	if got := gate.readsAfterRefusal.Load(); got == 0 {
		t.Fatal("the pass sent no read after a forbidden rule batch, want the reads to keep running")
	}
}

func TestBudgetSpentIsNotAPassErrorAndResumes(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "INBOX", Name: "INBOX", Type: "system"}}
	for index := range 600 {
		fake.add(gmailMessage(fmt.Sprintf("b%03d", index), "Shop <a@shop.example>", "Colis", "Il arrive", []string{mailbox.InboxLabel}, ruleFuture().Add(time.Duration(index)*time.Minute)))
	}
	_, connector, config := builtMailbox(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatalf("a pass whose request budget is spent returned %v, want nil", err)
	}
	if got := len(storedIDs(t, config)); got >= 600 {
		t.Fatalf("the first pass stored %d messages, want the budget to stop it early", got)
	}
	for range 5 {
		if err := syncOnce(connector, config, fake); err != nil {
			t.Fatalf("a resumed pass returned %v, want nil", err)
		}
		if len(storedIDs(t, config)) == 600 {
			return
		}
	}
	t.Fatalf("after five passes %d messages stored, want all 600", len(storedIDs(t, config)))
}

func TestRuleExclusionAppliesToAMatchedMessageBeforeSync(t *testing.T) {
	fake, instance, connector, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, connector, config, fake)
	stricter := config
	stricter.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "shop.example"}}
	excluding, err := connector.Build(context.Background(), stricter, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := excluding.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if !slices.Contains(storedIDs(t, stricter), "n1") {
		t.Fatal("n1 is not stored before the pass that applies the new exclusion")
	}
	output, err := excluding.Run(context.Background(), operationRuleTest, ruleCall(stricter, map[string]string{paramRuleName: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	if hits := decoded[[]searchHit](t, output.Data); slices.ContainsFunc(hits, func(hit searchHit) bool { return hit.ID == "n1" }) {
		t.Errorf("rule-test hits %v include n1, excluded after it matched", hits)
	}
	output, err = excluding.Run(context.Background(), operationLs, ruleCall(stricter, map[string]string{paramGroup: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	if items := decoded[[]summary](t, output.Data); slices.ContainsFunc(items, func(item summary) bool { return item.ID == "n1" }) {
		t.Error("ls group shop lists n1, excluded after it matched")
	}
}
