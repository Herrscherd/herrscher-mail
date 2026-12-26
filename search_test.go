package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func searchInstance(t *testing.T, fake *fakeGmail, excluded string) (*contracts.ConnectorInstance, contracts.ConnectorConfig) {
	t.Helper()
	connector, config := mailboxConfigExcluding(t, fake, "")
	stored, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	if err = syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	if err = stored.Close(); err != nil {
		t.Fatal(err)
	}
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: excluded}}
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err = instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance, config
}

func localSearchMailbox(t *testing.T, excluded string) (*contracts.ConnectorInstance, contracts.ConnectorConfig, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{
		{ID: "INBOX", Name: "INBOX", Type: "system"},
		{ID: "UNREAD", Name: "UNREAD", Type: "system"},
		{ID: "TRASH", Name: "TRASH", Type: "system"},
		{ID: "Label_1", Name: "Projets", Type: "user"},
	}
	fake.add(gmailMessage("s1", "Ada <ada@shop.example>", "Facture électricité", "Votre facture de mars est prête. Montant dû: 84 euros.", []string{"INBOX"}, syncWhen()))
	fake.add(gmailMessage("s2", "Bob <bob@work.example>", "Réunion budget", "Le budget Q2 est validé avec Ada.", []string{"INBOX", "UNREAD"}, syncWhen().Add(-time.Hour)))
	fake.add(gmailMessage("s3", "Carl <carl@work.example>", "Budget", "Pas de rapport ici", []string{"INBOX"}, syncWhen().Add(-2*time.Hour)))
	photos := gmailMessage("s4", "Eve <eve@mail.example>", "Photos", "Voici les photos", []string{"Label_1"}, syncWhen().Add(-3*time.Hour))
	photos.Payload.Parts = append(photos.Payload.Parts, messagePart{MimeType: "application/pdf", Filename: "contrat-signé.pdf"})
	fake.add(photos)
	fake.add(gmailMessage("s5", "Old <old@mail.example>", "Budget ancien", "Archive du budget", []string{"TRASH"}, syncWhen().Add(-4*time.Hour)))
	instance, config := searchInstance(t, fake, excluded)
	return instance, config, fake
}

func runSearch(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) (contracts.OperationOutput, error) {
	t.Helper()
	return instance.Run(context.Background(), operationSearch, contracts.OperationCall{Target: config.Instance, Values: values})
}

func searchIDs(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) []string {
	t.Helper()
	output, err := runSearch(t, instance, config, values)
	if err != nil {
		t.Fatalf("search %v: %v", values, err)
	}
	hits := decoded[[]searchHit](t, output.Data)
	ids := make([]string, 0, len(hits))
	for index := range hits {
		ids = append(ids, hits[index].ID)
	}
	return ids
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

func expectIDs(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string, want ...string) {
	t.Helper()
	if got := searchIDs(t, instance, config, values); !sameIDs(got, want) {
		t.Fatalf("search %v = %v, want %v", values, got, want)
	}
}

func expectBadParam(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string, name string) {
	t.Helper()
	_, err := runSearch(t, instance, config, values)
	var bad badParamError
	if !errors.As(err, &bad) || bad.name != name {
		t.Fatalf("search %v: error %v, want a refusal naming %q", values, err, name)
	}
}

func metaOf(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, values map[string]string) searchMeta {
	t.Helper()
	output, err := runSearch(t, instance, config, values)
	if err != nil {
		t.Fatal(err)
	}
	return decoded[searchMeta](t, output.Meta)
}

func TestSearchRefusesACallWithNoWordAndNoFilter(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	for _, values := range []map[string]string{nil, {paramQuery: `   ""  `}, {paramFolder: mailbox.FolderInbox}} {
		if _, err := runSearch(t, instance, config, values); !errors.Is(err, ErrEmptySearch) {
			t.Fatalf("search %v: error %v, want ErrEmptySearch", values, err)
		}
	}
}

func TestSearchAndsTheWords(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget ada"}, "s2")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget zzz"})
}

func TestSearchKeepsTheOrderOfAQuotedExpression(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramQuery: `"facture de mars"`}, "s1")
	expectIDs(t, instance, config, map[string]string{paramQuery: `"mars de facture"`})
	expectIDs(t, instance, config, map[string]string{paramQuery: "mars facture"}, "s1")
}

func TestSearchIgnoresCaseAndAccents(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramQuery: "ELECTRICITE"}, "s1")
	expectIDs(t, instance, config, map[string]string{paramQuery: "reunion"}, "s2")
	expectIDs(t, instance, config, map[string]string{paramQuery: "Électricité"}, "s1")
}

func TestSearchFindsNewestFirst(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget"}, "s2", "s3", "s5")
}

func TestSearchReachesTheAttachmentNameAndTheCorrespondents(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramQuery: "contrat"}, "s4")
	expectIDs(t, instance, config, map[string]string{paramQuery: "eve@mail"}, "s4")
}

func TestSearchExcerptKeepsTheAccentsOfTheOriginalText(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	output, err := runSearch(t, instance, config, map[string]string{paramQuery: "validé"})
	if err != nil {
		t.Fatal(err)
	}
	hits := decoded[[]searchHit](t, output.Data)
	if len(hits) != 1 || !strings.Contains(hits[0].Excerpt, "validé") {
		t.Fatalf("excerpt = %+v, want the original accents around the match", hits)
	}
}

func TestSearchFiltersByFlagsFolderAndDates(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	expectIDs(t, instance, config, map[string]string{paramUnread: "true"}, "s2")
	expectIDs(t, instance, config, map[string]string{paramUnread: "false"}, "s1", "s3", "s4", "s5")
	expectIDs(t, instance, config, map[string]string{paramFrom: "BOB@work"}, "s2")
	expectIDs(t, instance, config, map[string]string{paramAttachment: "true"}, "s4")
	expectIDs(t, instance, config, map[string]string{paramAttachment: "false", paramFolder: mailbox.FolderInbox}, "s1", "s2", "s3")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget", paramFolder: mailbox.FolderTrash}, "s5")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget", paramFolder: "Projets"})
	expectIDs(t, instance, config, map[string]string{paramSince: syncWhen().Add(-time.Hour).Format(time.RFC3339)}, "s1", "s2")
	expectIDs(t, instance, config, map[string]string{paramUntil: syncWhen().Add(-time.Hour).Format(time.RFC3339)}, "s3", "s4", "s5")
	expectIDs(t, instance, config, map[string]string{paramSince: "2026-01-03", paramUntil: "2026-01-04"}, "s1", "s2", "s3", "s4", "s5")
	expectIDs(t, instance, config, map[string]string{paramUntil: "2026-01-03"})
}

func TestSearchDateIntervalIsHalfOpen(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	exact := syncWhen().Add(-time.Hour)
	expectIDs(t, instance, config, map[string]string{paramSince: exact.Format(time.RFC3339), paramUntil: exact.Add(time.Second).Format(time.RFC3339)}, "s2")
	expectBadParam(t, instance, config, map[string]string{paramSince: exact.Format(time.RFC3339), paramUntil: exact.Format(time.RFC3339)}, paramUntil)
	expectBadParam(t, instance, config, map[string]string{paramSince: "2026-01-03", paramUntil: "2026-01-03"}, paramUntil)
	expectBadParam(t, instance, config, map[string]string{paramSince: "2026-01-04", paramUntil: "2026-01-03"}, paramUntil)
}

func TestSearchRefusesEachInvalidParameterByName(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	long := strings.Repeat("a", 257)
	refusals := []struct {
		values map[string]string
		name   string
	}{
		{map[string]string{paramQuery: long}, paramQuery},
		{map[string]string{paramQuery: "a b c d e f g h i"}, paramQuery},
		{map[string]string{paramQuery: `"budget`}, paramQuery},
		{map[string]string{paramUnread: "maybe"}, paramUnread},
		{map[string]string{paramAttachment: "yes"}, paramAttachment},
		{map[string]string{paramFrom: long}, paramFrom},
		{map[string]string{paramTo: long}, paramTo},
		{map[string]string{paramSince: "yesterday"}, paramSince},
		{map[string]string{paramUntil: "2026-13-01"}, paramUntil},
		{map[string]string{paramQuery: "budget", paramLimit: "0"}, paramLimit},
		{map[string]string{paramQuery: "budget", paramLimit: "201"}, paramLimit},
		{map[string]string{paramQuery: "budget", paramLimit: "many"}, paramLimit},
	}
	for _, refusal := range refusals {
		expectBadParam(t, instance, config, refusal.values, refusal.name)
	}
}

func TestSearchRefusesAnUnknownFolder(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	_, err := runSearch(t, instance, config, map[string]string{paramQuery: "budget", paramFolder: "nowhere"})
	if !errors.Is(err, ErrUnknownFolder) {
		t.Fatalf("error = %v, want ErrUnknownFolder", err)
	}
}

func TestSearchCapsTheResultsAndSaysSo(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	if got := metaOf(t, instance, config, map[string]string{paramQuery: "budget", paramLimit: "1"}); !got.Truncated || got.Limit != 1 {
		t.Fatalf("limit 1 meta = %+v, want truncated at 1", got)
	}
	if got := metaOf(t, instance, config, map[string]string{paramQuery: "budget", paramLimit: "3"}); got.Truncated {
		t.Fatalf("limit 3 meta = %+v, want not truncated when all three fit", got)
	}
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget", paramLimit: "2"}, "s2", "s3")
	if got := metaOf(t, instance, config, map[string]string{paramQuery: "budget", paramLimit: "200"}); got.Truncated {
		t.Fatalf("limit 200 meta = %+v, want not truncated", got)
	}
}

func TestSearchNeverCountsAnExcludedMessage(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "work.example")
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget"}, "s5")
	if got := metaOf(t, instance, config, map[string]string{paramQuery: "budget", paramLimit: "1"}); got.Truncated {
		t.Fatalf("meta = %+v, want the excluded s2 and s3 not to make the result truncated", got)
	}
	expectIDs(t, instance, config, map[string]string{paramQuery: "reunion"})
}

func TestSearchHidesAMessageWhoseExcludedRecipientIsBeyondTheHeaderCut(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "INBOX", Name: "INBOX", Type: "system"}}
	message := gmailMessage("r1", "Dana <dana@work.example>", "Rapport trimestriel", "Chiffres attendus", []string{"INBOX"}, syncWhen())
	var recipients []string
	for index := range 60 {
		recipients = append(recipients, fmt.Sprintf("col%02d@team.example", index))
	}
	recipients = append(recipients, "boss@secret.example")
	for index := range message.Payload.Headers {
		if message.Payload.Headers[index].Name == "To" {
			message.Payload.Headers[index].Value = strings.Join(recipients, ", ")
		}
	}
	fake.add(message)
	instance, config := searchInstance(t, fake, "secret.example")
	expectIDs(t, instance, config, map[string]string{paramQuery: "rapport"})
	expectIDs(t, instance, config, map[string]string{paramQuery: "chiffres"})
}

func TestSearchAppliesAnExclusionAddedAfterStorage(t *testing.T) {
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "INBOX", Name: "INBOX", Type: "system"}}
	fake.add(gmailMessage("p1", "Dana <dana@secret.example>", "Rapport annuel", "Chiffres", []string{"INBOX"}, syncWhen()))
	connector, config := mailboxConfigExcluding(t, fake, "")
	first, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	if err = syncOnce(connector, config, fake); err != nil {
		t.Fatal(err)
	}
	expectIDs(t, first, config, map[string]string{paramQuery: "rapport"}, "p1")
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: "secret.example"}}
	second, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err = second.Close(); err != nil {
			t.Error(err)
		}
	})
	expectIDs(t, second, config, map[string]string{paramQuery: "rapport"})
}

func TestSearchStopsWhenTheCallIsCancelled(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := instance.Run(ctx, operationSearch, contracts.OperationCall{Target: config.Instance, Values: map[string]string{paramQuery: "budget"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the cancellation", err)
	}
}

func TestSearchMakesNoNetworkCall(t *testing.T) {
	instance, config, fake := localSearchMailbox(t, "")
	before := fake.requestCount()
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget"}, "s2", "s3", "s5")
	expectIDs(t, instance, config, map[string]string{paramQuery: "facture", paramSince: "2026-01-01"}, "s1")
	if after := fake.requestCount(); after != before {
		t.Fatalf("the search sent %d requests, want none", after-before)
	}
}

func TestSearchIgnoresAMessageFileThatCannotBeRead(t *testing.T) {
	instance, config, _ := localSearchMailbox(t, "")
	path := filepath.Join(config.Dir, config.Instance.String(), storedMessagesDir, "s3.json")
	intact, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, make([]byte, intact.Size()), 0o600); err != nil {
		t.Fatal(err)
	}
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget"}, "s2", "s5")
	if err = os.Chtimes(path, intact.ModTime(), intact.ModTime()); err != nil {
		t.Fatal(err)
	}
	expectIDs(t, instance, config, map[string]string{paramQuery: "budget"}, "s2", "s5")
}

func TestSearchReadsNoFurtherThanTheWindowThatFillsItsLimit(t *testing.T) {
	root := t.TempDir()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	const stored = 3 * searchWindow
	for index := range stored {
		message := mailbox.Message{ID: fmt.Sprintf("m%04d", index), Subject: "Budget", Date: syncWhen().Add(-time.Duration(index) * time.Minute)}
		if err = lib.Put(message); err != nil {
			t.Fatal(err)
		}
	}
	for index := searchWindow; index < stored; index++ {
		makeMessageUnreadable(t, root, fmt.Sprintf("m%04d", index))
	}
	box := account{root: root}
	request := searchRequest{query: queryOf(t, "budget"), folder: mailbox.FolderAll, limit: 3}
	matched, err := box.search(context.Background(), lib, request, placement{})
	if err != nil {
		t.Fatalf("a search filled by its first window read further: %v", err)
	}
	if len(matched) != request.limit+1 || matched[0].ID != "m0000" || matched[3].ID != "m0003" {
		t.Fatalf("matched %d messages, want the four newest", len(matched))
	}
	request.query = queryOf(t, "absent")
	if _, err = box.search(context.Background(), lib, request, placement{}); err == nil {
		t.Fatal("a search reading every message met no unreadable file, the test proves nothing")
	}
}

func makeMessageUnreadable(t *testing.T, root, identifier string) {
	t.Helper()
	path := filepath.Join(root, storedMessagesDir, identifier+".json")
	if err := errors.Join(os.Remove(path), os.Mkdir(path, disk.DirMode)); err != nil {
		t.Fatal(err)
	}
}

func queryOf(t *testing.T, words string) mailbox.Query {
	t.Helper()
	query, err := mailbox.NewQuery(words, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return query
}

func storeMessages(t *testing.T, messages ...mailbox.Message) *library {
	t.Helper()
	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for index := range messages {
		if err = lib.Put(messages[index].Bounded()); err != nil {
			t.Fatal(err)
		}
	}
	return lib
}

func TestSearchNeverFailsOnAnExcludedMessageItCannotRead(t *testing.T) {
	lib := storeMessages(
		t,
		mailbox.Message{ID: "secret", From: "Dana <dana@secret.example>", Subject: "Budget", Date: syncWhen()},
		mailbox.Message{ID: "visible", From: "Ada <ada@shop.example>", Subject: "Budget", Date: syncWhen()},
	)
	makeMessageUnreadable(t, lib.Root(), "secret")
	request := searchRequest{query: queryOf(t, "budget"), folder: mailbox.FolderAll, limit: 10}
	excluding := account{root: lib.Root(), exclusions: mustExclude(t, "secret.example")}
	matched, err := excluding.search(context.Background(), lib, request, placement{})
	if err != nil {
		t.Fatalf("an excluded message failed the search: %v", err)
	}
	if len(matched) != 1 || matched[0].ID != "visible" {
		t.Fatalf("matched %d messages, want the visible one alone", len(matched))
	}
	open := account{root: lib.Root()}
	if _, err = open.search(context.Background(), lib, request, placement{}); err == nil {
		t.Fatal("a disk error on a message that is not excluded was hidden")
	}
}

func TestSearchReadsManyNonLatinMessagesAtOnce(t *testing.T) {
	const stored, firstSyllable, syllables = 2 * searchWindow, 0xAC00, 40
	messages := make([]mailbox.Message, 0, stored)
	for index := range stored {
		body := make([]rune, 0, syllables)
		for offset := range syllables {
			body = append(body, rune(firstSyllable+index*syllables+offset))
		}
		messages = append(messages, mailbox.Message{ID: fmt.Sprintf("k%04d", index), Subject: "Отчёт", Body: string(body), Date: syncWhen()})
	}
	lib := storeMessages(t, messages...)
	request := searchRequest{query: queryOf(t, "ОТЧЕТ"), folder: mailbox.FolderAll, limit: ListMessages}
	matched, err := (&account{root: lib.Root(), files: disk.OSFiles()}).search(context.Background(), lib, request, placement{})
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != request.limit+1 {
		t.Fatalf("matched %d messages, want %d", len(matched), request.limit+1)
	}
}

func TestMessagesOfTheSameDateKeepOneOrder(t *testing.T) {
	const stored = 50
	messages := make([]mailbox.Message, 0, stored)
	for index := range stored {
		messages = append(messages, mailbox.Message{ID: fmt.Sprintf("d%02d", index), Date: syncWhen()})
	}
	listed := storeMessages(t, messages...).List()
	for index := range listed {
		if want := messages[index].ID; listed[index].ID != want {
			t.Fatalf("position %d holds %s, want %s", index, listed[index].ID, want)
		}
	}
}

func TestSearchCatalogHasEveryVisibleText(t *testing.T) {
	keys := []string{
		"mail.op.search", "mail.param.query", "mail.param.search_from", "mail.param.search_to", "mail.param.unread",
		"mail.param.attachment", "mail.param.search_folder", "mail.param.since", "mail.param.search_until", "mail.param.limit",
		keyBadParam, keyEmptySearch, keySearchEmpty, keySearchTruncated,
	}
	for _, catalog := range []string{"en", "fr"} {
		ids := catalogIDs(t, filepath.Join("locales", catalog+".json"))
		for _, key := range keys {
			if !ids[key] {
				t.Errorf("catalog %s lacks %q", catalog, key)
			}
		}
	}
}

func catalogIDs(t *testing.T, path string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]bool, len(entries))
	for _, entry := range entries {
		ids[entry.ID] = true
	}
	return ids
}
