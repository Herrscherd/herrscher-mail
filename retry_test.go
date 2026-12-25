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
	"sync/atomic"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func syncedMailbox(t *testing.T, count int) (*fakeGmail, *contracts.Connector, contracts.ConnectorConfig, []string) {
	t.Helper()
	fake := newFakeGmail()
	ids := seedMessages(fake, count)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	return fake, connector, config, ids
}

func maxFetches(fetched []string) int {
	counts := make(map[string]int)
	most := 0
	for _, id := range fetched {
		counts[id]++
		most = max(most, counts[id])
	}
	return most
}

func TestAnUnreadableMinimalAnswerDoesNotStopTheOtherMessages(t *testing.T) {
	fake, connector, config, ids := syncedMailbox(t, 4)
	fake.poisoned[ids[0]] = "minimal"
	fake.relabel(ids[0], []string{"INBOX", gmailStarred})
	fake.vanish(ids[1])
	fake.relabel(ids[2], []string{"INBOX", gmailStarred})
	fake.expireCursors()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(storedIDs(t, config), ids[1]) {
		t.Fatalf("the message %s deleted remotely is still stored after the pass", ids[1])
	}
	if !storedMessage(t, config, ids[2]).Starred {
		t.Fatal("the label change of a message after an unreadable one was not applied")
	}
	delete(fake.poisoned, ids[0])
	convergeWithin(t, fake, connector, config, 3)
	assertConverged(t, fake, config)
}

func TestAMetadataUnreadableAtListingArrivesOnceReadable(t *testing.T) {
	fake, connector, config, _ := syncedMailbox(t, 2)
	fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	fake.poisoned["c01"] = "metadata"
	fake.expireCursors()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.keepCursors()
	if slices.Contains(storedIDs(t, config), "c01") {
		t.Fatal("a message whose metadata was unreadable is stored")
	}
	delete(fake.poisoned, "c01")
	mark := len(fake.paths)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(storedIDs(t, config), "c01") {
		t.Fatal("the message never arrived once its metadata became readable")
	}
	if slices.Contains(fake.paths[mark:], "/users/me/profile") {
		t.Fatal("the recovering pass restarted the cursor")
	}
}

func TestAPersistentServerErrorOnOneMessageNeverBlocksTheOthers(t *testing.T) {
	t.Run("during the listing", func(t *testing.T) {
		fake, connector, config, _ := syncedMailbox(t, 2)
		fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
		fake.add(gmailMessage("c02", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(2*time.Hour)))
		fake.unavailable["c01"] = true
		fake.expireCursors()
		assertOthersLandWhileBlocked(t, fake, connector, config, "c01", "c02")
	})
	t.Run("during the history", func(t *testing.T) {
		fake, connector, config, _ := syncedMailbox(t, 2)
		fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
		fake.add(gmailMessage("c02", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(2*time.Hour)))
		fake.unavailable["c01"] = true
		assertOthersLandWhileBlocked(t, fake, connector, config, "c01", "c02")
	})
	t.Run("during the verification", func(t *testing.T) {
		fake, connector, config, ids := syncedMailbox(t, 2)
		fake.add(gmailMessage("c02", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
		fake.unavailable[ids[0]] = true
		fake.relabel(ids[1], []string{"INBOX", gmailStarred})
		fake.expireCursors()
		if err := syncOnce(connector, config, fake); err == nil {
			t.Fatalf("the pass completed although %s answered 500 during verification", ids[0])
		}
		fake.keepCursors()
		passLoggingFailure(t, connector, config, fake)
		if !storedMessage(t, config, ids[1]).Starred {
			t.Fatalf("the label change of %s, verified after the failing %s, was not applied", ids[1], ids[0])
		}
		delete(fake.unavailable, ids[0])
		convergeWithin(t, fake, connector, config, 5)
		assertConverged(t, fake, config)
	})
}

func assertOthersLandWhileBlocked(t *testing.T, fake *fakeGmail, connector *contracts.Connector, config contracts.ConnectorConfig, blocked, other string) {
	t.Helper()
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatalf("the pass completed although %s answered 500", blocked)
	}
	fake.keepCursors()
	passLoggingFailure(t, connector, config, fake)
	if !slices.Contains(storedIDs(t, config), other) {
		t.Fatalf("while %s answers 500, %s is not stored", blocked, other)
	}
	delete(fake.unavailable, blocked)
	convergeWithin(t, fake, connector, config, 5)
	assertConverged(t, fake, config)
}

func TestABrokenLocalCopyAnsweringServerErrorDoesNotBlockNewMail(t *testing.T) {
	fake, connector, config, ids := syncedMailbox(t, 3)
	damaged := filepath.Join(instanceRoot(config), messagesDir, ids[0]+".json")
	if err := os.WriteFile(damaged, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.unavailable[ids[0]] = true
	fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	passLoggingFailure(t, connector, config, fake)
	if !slices.Contains(storedIDs(t, config), "c01") {
		t.Fatal("a new message does not arrive while a broken local copy answers 500")
	}
}

func TestAMessageRecoveringWhileAnotherKeepsFailingIsCaught(t *testing.T) {
	fake, connector, config, _ := syncedMailbox(t, 2)
	fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	fake.add(gmailMessage("c02", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(2*time.Hour)))
	fake.unavailable["c01"] = true
	fake.unavailable["c02"] = true
	for range 2 {
		passLoggingFailure(t, connector, config, fake)
	}
	delete(fake.unavailable, "c02")
	for range 3 {
		passLoggingFailure(t, connector, config, fake)
	}
	stored := storedIDs(t, config)
	if !slices.Contains(stored, "c02") {
		t.Fatalf("stored %v: c02 recovered but was not caught while c01 kept failing", stored)
	}
	if slices.Contains(stored, "c01") {
		t.Fatal("c01 is stored although it never answered")
	}
}

func TestAListingSplitByTheBudgetNeverFetchesAnExaminedMessageAgain(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 240)
	for index := range 600 {
		fake.add(gmailMessage(fmt.Sprintf("b%03d", index), "Banque <x@bank.example>", "Relevé", "x", []string{"INBOX"}, syncWhen().Add(time.Duration(index)*time.Minute)))
	}
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := len(storedIDs(t, config)); got >= 240 {
		t.Fatalf("the first pass stored %d messages, the listing was meant to outgrow its budget", got)
	}
	for range 10 {
		passLoggingFailure(t, connector, config, fake)
	}
	if got := len(storedIDs(t, config)); got != 240 {
		t.Fatalf("stored %d messages, want 240", got)
	}
	excluded := slices.DeleteFunc(slices.Clone(fake.metadataFetch), func(id string) bool { return len(id) != 4 || !strings.HasPrefix(id, "b") })
	if most := maxFetches(excluded); most != 1 {
		t.Fatalf("an excluded message was examined %d times across passes, want 1", most)
	}
	if most := maxFetches(fake.metadataFetch); most > 2 {
		t.Fatalf("a message cut from its content by the budget was examined %d times, want at most 2", most)
	}
	if most := maxFetches(fake.fullFetch); most > 1 {
		t.Fatalf("a message was fetched %d times in full across passes", most)
	}
}

func TestAnExclusionAddedLaterRemovesTheMessageEvenWhenThePassFails(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("b01", "Banque <x@bank.example>", "Relevé", "x", []string{"INBOX"}, syncWhen()))
	connector, config := mailboxConfigExcluding(t, fake, "other.example")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(storedIDs(t, config), "b01") {
		t.Fatal("the message from bank.example is not stored before the exclusion")
	}
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}}
	fake.failNext(1)
	if err := syncOnce(connector, config, fake); err == nil {
		t.Fatal("the pass completed although its first request was refused")
	}
	if slices.Contains(storedIDs(t, config), "b01") {
		t.Fatal("a message excluded after storage stayed on disk after a failed pass")
	}
}

func TestAnExclusionAddedLaterRemovesTheMessageAfterASuccessfulPass(t *testing.T) {
	fake := newFakeGmail()
	fake.add(gmailMessage("b01", "Banque <x@bank.example>", "Relevé", "x", []string{"INBOX"}, syncWhen()))
	connector, config := mailboxConfigExcluding(t, fake, "other.example")
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(storedIDs(t, config), "b01") {
		t.Fatal("a message excluded after storage stayed on disk after a successful pass")
	}
}

func TestAnUnreadableLabelsFileIsTreatedAsAbsent(t *testing.T) {
	_, _, config, _ := syncedMailbox(t, 1)
	damaged := []byte(`[{"id":"secret-label-id",`)
	if err := os.WriteFile(filepath.Join(instanceRoot(config), labelsFile), damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	labels, err := lib.labels()
	if err != nil {
		t.Fatalf("labels of a damaged file = %v, want no error", err)
	}
	if len(labels) != 0 {
		t.Fatalf("labels of a damaged file = %v, want none", labels)
	}
}

func TestAReadRefusedForAQuotaIsRetriedAndAPermissionIsNot(t *testing.T) {
	cases := []struct {
		reason   string
		attempts int32
	}{
		{reason: "userRateLimitExceeded", attempts: maxAttempts},
		{reason: "insufficientPermissions", attempts: 1},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusForbidden)
				if _, err := fmt.Fprintf(w, `{"error":{"errors":[{"reason":%q}]}}`, tc.reason); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			client := gmailClient{base: server.URL, http: server.Client(), token: "token", backoff: time.Millisecond}
			_, err := client.metadata(context.Background(), "0a1")
			status, found := errors.AsType[*apiError](err)
			if !found || status.code != http.StatusForbidden {
				t.Fatalf("a refused read = %v, want an apiError with status 403", err)
			}
			if strings.Contains(err.Error(), tc.reason) {
				t.Errorf("the error carries the response body: %q", err)
			}
			if hits.Load() != tc.attempts {
				t.Errorf("the read was sent %d times, want %d", hits.Load(), tc.attempts)
			}
		})
	}
}
