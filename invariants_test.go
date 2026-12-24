package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"golang.org/x/net/idna"
)

func instanceRoot(config contracts.ConnectorConfig) string {
	return filepath.Join(config.Dir, config.Instance.String())
}

func sortedCopy(values []string) []string {
	copied := slices.Clone(values)
	slices.Sort(copied)
	return copied
}

func assertConverged(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig) {
	t.Helper()
	remote := fake.remoteIDs()
	if got := storedIDs(t, config); !slices.Equal(got, remote) {
		t.Fatalf("stored %v, want the remote %v", got, remote)
	}
	for _, id := range remote {
		got := sortedCopy(storedMessage(t, config, id).LabelIDs)
		if want := sortedCopy(fake.labelsOf(id)); !slices.Equal(got, want) {
			t.Fatalf("message %s has labels %v, want the remote %v", id, got, want)
		}
	}
}

func assertIndexMatchesFiles(t *testing.T, config contracts.ConnectorConfig) {
	t.Helper()
	root := instanceRoot(config)
	data, err := os.ReadFile(filepath.Join(root, indexFile))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var indexed []indexedEntry
	if err = json.Unmarshal(data, &indexed); err != nil {
		t.Fatalf("index is unreadable after a failed pass: %v", err)
	}
	var indexedIDs []string
	for index := range indexed {
		entry := &indexed[index]
		indexedIDs = append(indexedIDs, entry.Message.ID)
	}
	entries, err := os.ReadDir(filepath.Join(root, messagesDir))
	if err != nil {
		t.Fatal(err)
	}
	var fileIDs []string
	for _, entry := range entries {
		fileIDs = append(fileIDs, strings.TrimSuffix(entry.Name(), ".json"))
	}
	if !slices.Equal(sortedCopy(indexedIDs), sortedCopy(fileIDs)) {
		t.Fatalf("index %v disagrees with the message files %v", sortedCopy(indexedIDs), sortedCopy(fileIDs))
	}
}

func churnedMailbox(t *testing.T, expire bool) (*fakeGmail, *contracts.Connector, contracts.ConnectorConfig) {
	t.Helper()
	fake := newFakeGmail()
	ids := seedMessages(fake, 10)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.add(gmailMessage("a01", "Shop <a@shop.example>", "Nouveau", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	fake.add(gmailMessage("a02", "Shop <a@shop.example>", "Nouveau 2", "x", []string{"INBOX"}, syncWhen().Add(2*time.Hour)))
	fake.remove(ids[1])
	fake.relabel(ids[3], []string{"INBOX", "STARRED"})
	fake.relabel(ids[4], []string{"UNREAD"})
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.withSnoozes(func(dates map[string]time.Time) { dates[ids[4]] = syncWhen().Add(-time.Hour) }); err != nil {
		t.Fatal(err)
	}
	if expire {
		fake.vanish(ids[2])
		fake.expireCursorsBeforeLastChange()
	}
	return fake, connector, config
}

func passLoggingFailure(t *testing.T, connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail) {
	t.Helper()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Logf("pass with a failed request: %v", err)
	}
}

func assertRemoteMessagesKept(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig, before []string) {
	t.Helper()
	stored := storedIDs(t, config)
	remote := fake.remoteIDs()
	for _, id := range before {
		if slices.Contains(remote, id) && !slices.Contains(stored, id) {
			t.Fatalf("a failed pass removed %s, which is still on the remote", id)
		}
	}
}

func convergeWithin(t *testing.T, fake *fakeGmail, connector *contracts.Connector, config contracts.ConnectorConfig, passes int) {
	t.Helper()
	for range passes {
		passLoggingFailure(t, connector, config, fake)
		if holdsRemoteState(t, fake, config) {
			return
		}
	}
}

func holdsRemoteState(t *testing.T, fake *fakeGmail, config contracts.ConnectorConfig) bool {
	t.Helper()
	remote := fake.remoteIDs()
	if !slices.Equal(storedIDs(t, config), remote) {
		return false
	}
	for _, id := range remote {
		if !slices.Equal(sortedCopy(storedMessage(t, config, id).LabelIDs), sortedCopy(fake.labelsOf(id))) {
			return false
		}
	}
	return true
}

func requestsOfOnePass(t *testing.T, expire bool) int {
	t.Helper()
	fake, connector, config := churnedMailbox(t, expire)
	before := fake.requestCount()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertConverged(t, fake, config)
	return fake.requestCount() - before
}

func TestAFailedRequestAtAnyPointLosesNothingAndConverges(t *testing.T) {
	t.Parallel()
	modes := []struct {
		name string
		mode failure
	}{
		{"forbidden", failure{status: http.StatusForbidden, times: 1}},
		{"unauthorized", failure{status: http.StatusUnauthorized, times: 1}},
		{"connection cut for every attempt", failure{cut: true, times: maxAttempts}},
		{"rate limited for every attempt", failure{status: http.StatusTooManyRequests, times: maxAttempts}},
		{"server error for every attempt", failure{status: http.StatusInternalServerError, times: maxAttempts}},
	}
	for _, expire := range []bool{false, true} {
		requests := requestsOfOnePass(t, expire)
		for _, tc := range modes {
			for offset := 1; offset <= requests; offset++ {
				t.Run(fmt.Sprintf("%s/expire=%v/request=%d", tc.name, expire, offset), func(t *testing.T) {
					t.Parallel()
					fake, connector, config := churnedMailbox(t, expire)
					before := storedIDs(t, config)
					fake.failRequests(offset, tc.mode)
					if err := syncOnce(connector, config, fake); err == nil {
						t.Fatal("the pass hides its failed request")
					}
					assertIndexMatchesFiles(t, config)
					assertRemoteMessagesKept(t, fake, config, before)
					convergeWithin(t, fake, connector, config, 10)
					assertConverged(t, fake, config)
				})
			}
		}
	}
}

func TestAMailArrivingDuringTheFirstListingIsVisibleAtTheNextPass(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 250)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.add(gmailMessage("ff0", "Shop <a@shop.example>", "Arrivée", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	for range 40 {
		if err := syncOnce(connector, config, fake); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(storedIDs(t, config), "ff0") {
			return
		}
	}
	t.Fatal("the mail that arrived during the first listing never became visible")
}

func TestAnExpiredCursorCatchesDeletionsAndLabelChangesAfterVerification(t *testing.T) {
	fake, connector, config := churnedMailbox(t, true)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertConverged(t, fake, config)
}

func TestAHistoryAnswerWithoutHistoryIDRestartsTheCursor(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 3)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	fake.omitHistoryID = true
	fake.add(gmailMessage("c01", "Shop <a@shop.example>", "Colis", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertConverged(t, fake, config)
}

func TestACorruptSyncFileIsReplacedWithoutDeletingAnyMessage(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 3)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	before := storedIDs(t, config)
	if err := os.WriteFile(filepath.Join(instanceRoot(config), syncFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, config); !slices.Equal(got, before) {
		t.Fatalf("stored %v after a corrupt sync file, want %v", got, before)
	}
}

func TestACorruptMessageFileIsHiddenThenRedownloaded(t *testing.T) {
	fake := newFakeGmail()
	ids := seedMessages(fake, 3)
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(instanceRoot(config), messagesDir, ids[0]+".json")
	if err := os.WriteFile(damaged, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	_, getErr := lib.get(ids[0])
	var unreadable *unreadableStoredMessageError
	if !errors.As(getErr, &unreadable) || unreadable.id != ids[0] {
		t.Fatalf("reading the damaged message = %v, want an unreadable message error naming %s", getErr, ids[0])
	}
	if got := storedIDs(t, config); slices.Contains(got, ids[0]) {
		t.Fatalf("listing %v still shows the damaged message", got)
	}
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	assertConverged(t, fake, config)
}

func TestDeeplyNestedHTMLKeepsItsText(t *testing.T) {
	markup := strings.Repeat("<div>", 10000) + "texte utile" + strings.Repeat("</div>", 10000)
	if got := htmlText(markup); !strings.Contains(got, "texte utile") {
		t.Fatalf("htmlText lost the text of a deeply nested message")
	}
}

func TestAnUnreadableFullAnswerIsStoredTruncatedAndSyncGoesOn(t *testing.T) {
	fake := newFakeGmail()
	ids := seedMessages(fake, 3)
	fake.poisoned[ids[1]] = "full"
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, config); !slices.Equal(got, fake.remoteIDs()) {
		t.Fatalf("stored %v, want every remote message %v", got, fake.remoteIDs())
	}
	if !storedMessage(t, config, ids[1]).Truncated {
		t.Fatal("the message whose full answer was unreadable is not marked truncated")
	}
}

func TestAnInvalidRemoteIdentifierIsSkippedBeforeAnyCall(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 1)
	fake.add(gmailMessage("../evil", "Shop <a@shop.example>", "Mauvais", "x", []string{"INBOX"}, syncWhen()))
	fake.add(gmailMessage("c02", "Shop <a@shop.example>", "Bon", "x", []string{"INBOX"}, syncWhen().Add(time.Hour)))
	connector, config := mailboxConfig(t, fake)
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	for _, path := range fake.paths {
		if strings.Contains(path, "evil") {
			t.Fatalf("the server received a request for the invalid identifier: %s", path)
		}
	}
	got := storedIDs(t, config)
	if slices.Contains(got, "../evil") || !slices.Contains(got, "c02") {
		t.Fatalf("stored %v, want c02 without the invalid identifier", got)
	}
}

func TestASearchTransportErrorNeverCarriesTheQueryOrTheAddress(t *testing.T) {
	client := gmailClient{base: "http://127.0.0.1:1/users/me", http: http.DefaultClient, token: "access-1"}
	_, err := client.searchIDs(context.Background(), "subject:\"Point budget\" from:ana@example.test", 5)
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("searchIDs = %v, want ErrUnreachable", err)
	}
	for _, secret := range []string{"127.0.0.1", "Point budget", "ana@example.test"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("the error %q carries %q", err.Error(), secret)
		}
	}
}

func TestAnIdeographicLookalikeDomainIsNotExcluded(t *testing.T) {
	excluded, err := parseExclusions("société.fr")
	if err != nil {
		t.Fatal(err)
	}
	punycode, err := idna.Lookup.ToASCII("société.fr")
	if err != nil {
		t.Fatal(err)
	}
	if !excluded.excludes("Banque <x@" + punycode + ">") {
		t.Fatal("the punycode form of the excluded domain is not excluded")
	}
	if excluded.excludes("x@societe.fr") {
		t.Fatal("a different domain is excluded by a lookalike")
	}
}

func TestTheStoredMessagesStayUnderTheCapAndTheOldestAreNeverFetched(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 5002 messages")
	}
	fake := newFakeGmail()
	ids := seedMessages(fake, maxStoredMessages+2)
	connector, config := mailboxConfig(t, fake)
	expected := slices.Clone(ids[:maxStoredMessages])
	slices.Sort(expected)
	for range 60 {
		if err := syncOnce(connector, config, fake); err != nil {
			t.Fatal(err)
		}
		if slices.Equal(storedIDs(t, config), expected) {
			break
		}
	}
	if got := storedIDs(t, config); !slices.Equal(got, expected) {
		t.Fatalf("stored %d messages, want the newest %d", len(got), len(expected))
	}
	for _, id := range ids[maxStoredMessages:] {
		if slices.Contains(fake.fullFetch, id) {
			t.Fatalf("the message %s beyond the cap was fetched in full", id)
		}
	}
}

func TestAPassNeverSpendsMoreRequestsThanItsBudget(t *testing.T) {
	fake := newFakeGmail()
	seedMessages(fake, 250)
	connector, config := mailboxConfig(t, fake)
	before := fake.requestCount()
	if err := syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if spent := fake.requestCount() - before; spent > requestsPerPass {
		t.Fatalf("one pass sent %d requests, the budget is %d", spent, requestsPerPass)
	}
}
