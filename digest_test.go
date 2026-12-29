package mail

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	digestThread   = "thread-d"
	digestsName    = "digests.json"
	heavyBodyBytes = 64 << 10
)

func digestMailbox(t *testing.T, fake *fakeGmail, excluded string, clock func() time.Time) (*contracts.Connector, contracts.ConnectorConfig, *contracts.ConnectorInstance) {
	t.Helper()
	connector, config := mailboxConfigWith(t, fake, excluded, disk.OSFiles(), clock)
	return connector, config, builtFrom(t, connector, config, fake)
}

func builtFrom(t *testing.T, connector *contracts.Connector, config contracts.ConnectorConfig, fake *fakeGmail) *contracts.ConnectorInstance {
	t.Helper()
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return instance
}

func runDigestOp(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, operation string, values map[string]string) (contracts.OperationOutput, error) {
	t.Helper()
	return instance.Run(context.Background(), operation, editCall(t, config, mailbox.FolderAll, values))
}

func writeSummary(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id, text, points string) {
	t.Helper()
	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: id, paramSummary: text, paramPoints: points}); err != nil {
		t.Fatal(err)
	}
}

func threadOf(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) (threadListing, error) {
	t.Helper()
	output, err := runDigestOp(t, instance, config, operationThread, map[string]string{paramID: id})
	if err != nil {
		return threadListing{}, err
	}
	return decoded[threadListing](t, output.Data), nil
}

func mustThreadOf(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string) threadListing {
	t.Helper()
	listing, err := threadOf(t, instance, config, id)
	if err != nil {
		t.Fatal(err)
	}
	return listing
}

func wantOneSummary(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, id string, stale bool) {
	t.Helper()
	entries := digestListingOf(t, instance, config).Entries
	if len(entries) != 1 || entries[0].ID != id || entries[0].Stale != stale || entries[0].Subject != "Re: relance" {
		t.Fatalf("entries = %+v, want one summary on %s, stale %v", entries, id, stale)
	}
}

func digestListingOf(t *testing.T, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig) digestsListing {
	t.Helper()
	output, err := runDigestOp(t, instance, config, operationDigests, nil)
	if err != nil {
		t.Fatal(err)
	}
	return decoded[digestsListing](t, output.Data)
}

func TestASummaryCoversTheThreadUpToItsLastMessageAndGoesStale(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	for index, id := range []string{"d1", "d2"} {
		raw := gmailMessage(id, friendAddress, "Re: relance", "Merci "+id, []string{mailbox.InboxLabel}, base.Add(time.Duration(index+1)*time.Minute))
		raw.ThreadID = digestThread
		fake.add(raw)
	}
	syncOK(t, connector, config, fake)

	writeSummary(t, instance, config, "d2", "  Le point de la semaine  ", "premier\n\n  deuxième  ")
	listing := mustThreadOf(t, instance, config, "d1")
	if len(listing.Messages) != 2 || listing.Messages[0].ID != "d1" || listing.Messages[1].ID != "d2" {
		t.Fatalf("thread = %+v, want d1 then d2", listing.Messages)
	}
	if first, last := listing.Messages[0].Body, listing.Messages[1].Body; first != "Merci d1" || last != "Merci d2" {
		t.Fatalf("bodies = %q and %q, want the text of each message", first, last)
	}
	if listing.Digest == nil || listing.Digest.Stale || listing.Digest.Text != "Le point de la semaine" {
		t.Fatalf("digest = %+v, want a current summary with trimmed text", listing.Digest)
	}
	if got := listing.Digest.Points; len(got) != 2 || got[1] != "deuxième" {
		t.Fatalf("points = %q, want the two non-blank lines", got)
	}

	fake.add(replyMail("d3", digestThread, friendAddress, base.Add(3*time.Minute)))
	syncOK(t, connector, config, fake)
	if digest := mustThreadOf(t, instance, config, "d3").Digest; digest == nil || !digest.Stale {
		t.Fatalf("digest = %+v, want a stale summary once d3 arrives", digest)
	}
	wantOneSummary(t, instance, config, "d2", true)

	writeSummary(t, instance, config, "d3", "À jour", "")
	wantOneSummary(t, instance, config, "d3", false)
}

func TestASummaryRefusesAnUnknownMessageAndABadText(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	syncOK(t, connector, config, fake)

	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: "absent", paramSummary: "x"}); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("summary of an absent message error = %v, want ErrNoMessage", err)
	}
	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: "d1", paramSummary: " \n "}); !errors.Is(err, ErrBadDigest) {
		t.Fatalf("empty summary error = %v, want ErrBadDigest", err)
	}
	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: "d1", paramSummary: "x", paramPoints: "\n" + string(make([]byte, mailbox.MaxPointBytes+1))}); !errors.Is(err, ErrBadDigest) {
		t.Fatalf("long point error = %v, want ErrBadDigest", err)
	}
	if listing := digestListingOf(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("entries = %+v, want none after refused writes", listing.Entries)
	}
}

func TestAThreadHidesExcludedMessagesAsReadDoes(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	fake.add(sentMail("b1", bankAddress, digestThread, base.Add(2*time.Minute)))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "d1", "Avant la banque", "")

	listing := mustThreadOf(t, instance, config, "d1")
	if len(listing.Messages) != 1 || listing.Digest == nil || listing.Digest.Stale {
		t.Fatalf("thread = %+v, want d1 alone with its current summary", listing)
	}
	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: "b1", paramSummary: "résumé caché"}); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("summary of an excluded message error = %v, want ErrNoMessage", err)
	}
	if _, err := threadOf(t, instance, config, "b1"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("thread of an excluded message error = %v, want ErrNoMessage", err)
	}
	if _, err := instance.Run(context.Background(), operationRead, editCall(t, config, mailbox.FolderAll, map[string]string{paramID: "b1"})); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("read of the same excluded message error = %v, want ErrNoMessage", err)
	}
}

func TestAThreadHidesAMessageExcludedSinceTheLastPass(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "", time.Now)
	fake.add(replyMail("d1", digestThread, friendAddress, base))
	fake.add(sentMail("s1", bankAddress, digestThread, base.Add(time.Minute)))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "s1", "Couvre la banque", "")
	if listing := mustThreadOf(t, instance, config, "d1"); len(listing.Messages) != 2 || listing.Digest == nil {
		t.Fatalf("thread = %+v, want both messages and the summary before the exclusion", listing)
	}

	hidden := excluding(config, "bank.example")
	listing := mustThreadOf(t, builtFrom(t, connector, hidden, fake), hidden, "d1")
	if len(listing.Messages) != 1 || listing.Total != 1 || listing.Messages[0].ID != "d1" {
		t.Fatalf("messages = %+v, total %d, want d1 alone", listing.Messages, listing.Total)
	}
	if listing.Digest != nil {
		t.Fatalf("digest = %+v, want none: it covers an excluded message", listing.Digest)
	}
}

func TestAThreadIsBoundedAndKeepsTheNewestMessages(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	total := maxThreadMessages + 3
	for index := range total {
		fake.add(replyMail(messageIDAt(index), digestThread, friendAddress, base.Add(time.Duration(index+1)*time.Minute)))
	}
	syncOK(t, connector, config, fake)

	listing := mustThreadOf(t, instance, config, messageIDAt(0))
	if !listing.Truncated || listing.Total != total || len(listing.Messages) != maxThreadMessages {
		t.Fatalf("thread = %d messages, truncated %v, total %d, want %d, truncated, total %d", len(listing.Messages), listing.Truncated, listing.Total, maxThreadMessages, total)
	}
	if last := listing.Messages[len(listing.Messages)-1].ID; last != messageIDAt(total-1) {
		t.Fatalf("last message = %s, want the newest", last)
	}
}

func messageIDAt(index int) string {
	return "m" + string(rune('a'+index/26)) + string(rune('a'+index%26))
}

func TestAPassErasesASummaryCoveringAMessageThatBecomesExcluded(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "", followClock(&now))
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	fake.add(sentMail("s1", bankAddress, digestThread, base.Add(2*time.Minute)))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "s1", "Couvre la banque", "")
	if listing := digestListingOf(t, instance, config); len(listing.Entries) != 1 {
		t.Fatalf("entries = %+v, want the summary before the exclusion", listing.Entries)
	}

	hidden := excluding(config, "bank.example")
	excludingInstance := builtFrom(t, connector, hidden, fake)
	syncOK(t, connector, hidden, fake)
	if listing := digestListingOf(t, excludingInstance, hidden); len(listing.Entries) != 0 {
		t.Fatalf("entries = %+v, want the summary erased by the pass", listing.Entries)
	}
	if _, err := os.Stat(filepath.Join(config.Dir, config.Instance.String(), digestsName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("digests file stat error = %v, want it removed", err)
	}
}

func TestAnUnreadableDigestsFileIsKeptAndReported(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	syncOK(t, connector, config, fake)
	path := filepath.Join(config.Dir, config.Instance.String(), digestsName)
	if err := os.WriteFile(path, []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := runDigestOp(t, instance, config, operationDigests, nil)
	if !errors.Is(err, ErrDigestsUnreadable) {
		t.Fatalf("digests error = %v, want ErrDigestsUnreadable", err)
	}
	if _, err := runDigestOp(t, instance, config, operationDigest, map[string]string{paramID: "d1", paramSummary: "nouveau"}); !errors.Is(err, ErrDigestsUnreadable) {
		t.Fatalf("write error = %v, want ErrDigestsUnreadable", err)
	}
	kept, readErr := os.ReadFile(path)
	if readErr != nil || string(kept) != "{pas du json" {
		t.Fatalf("file after refused writes = %q, %v, want it kept as it was", kept, readErr)
	}
}

func TestRemovingASummaryClearsItsThreadOnce(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "d1", "À retirer", "")

	first, err := runDigestOp(t, instance, config, operationDigestRemove, map[string]string{paramID: "d1"})
	if err != nil || !decoded[digestRemoval](t, first.Data).Removed {
		t.Fatalf("first removal = %+v, %v, want removed", first, err)
	}
	second, err := runDigestOp(t, instance, config, operationDigestRemove, map[string]string{paramID: "d1"})
	if err != nil || decoded[digestRemoval](t, second.Data).Removed {
		t.Fatalf("second removal = %+v, %v, want nothing removed", second, err)
	}
	if listing := digestListingOf(t, instance, config); len(listing.Entries) != 0 {
		t.Fatalf("entries = %+v, want none", listing.Entries)
	}
}

func TestAFullThreadOfHeavyBoundedMessagesFitsTheOperationCeiling(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	subject := strings.Repeat("\x01", mailbox.MaxFieldBytes)
	name := strings.Repeat("\x01", mailbox.MaxFieldBytes)
	body := strings.Repeat("\x01", heavyBodyBytes)
	for index := range maxThreadMessages {
		raw := gmailMessage(messageIDAt(index), friendAddress, subject, body, []string{mailbox.InboxLabel}, base.Add(time.Duration(index+1)*time.Minute))
		raw.ThreadID = digestThread
		for range mailbox.MaxAttachments {
			raw.Payload.Parts = append(raw.Payload.Parts, messagePart{MimeType: "application/octet-stream", Filename: name, Body: partBody{Size: 1}})
		}
		fake.add(raw)
	}
	syncOK(t, connector, config, fake)

	listing := mustThreadOf(t, instance, config, messageIDAt(0))
	if listing.Truncated || len(listing.Messages) != maxThreadMessages {
		t.Fatalf("thread = %d messages, truncated %v, want %d whole", len(listing.Messages), listing.Truncated, maxThreadMessages)
	}
	if attachments := len(listing.Messages[0].Attachments); attachments != mailbox.MaxAttachments {
		t.Fatalf("attachments of the first message = %d, want %d: the listing does not carry the heavy part", attachments, mailbox.MaxAttachments)
	}
	if got := len(listing.Messages[0].Body); got != heavyBodyBytes {
		t.Fatalf("body of the first message = %d bytes, want %d: the listing does not carry the heavy part", got, heavyBodyBytes)
	}
	encoded, err := json.Marshal(listing)
	if err != nil || len(encoded) > threadDataBytes {
		t.Fatalf("encoded thread = %d bytes, %v, want at most %d", len(encoded), err, threadDataBytes)
	}
}

func TestAnUnreadableSummaryFileDoesNotBlockTheExclusion(t *testing.T) {
	fake, connector, config := storedBankAndFriend(t)
	path := filepath.Join(instanceRoot(config), digestsName)
	if err := os.WriteFile(path, []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(connector, config, fake); !errors.Is(err, ErrDigestsUnreadable) {
		t.Fatalf("sync error = %v, want ErrDigestsUnreadable", err)
	}
	ids := storedIDs(t, config)
	if slices.Contains(ids, "b01") {
		t.Error("a message excluded stayed on disk because the summaries were unreadable")
	}
	if !slices.Contains(ids, "b02") {
		t.Error("a message that is not excluded was removed with the summaries")
	}
	if kept, err := os.ReadFile(path); err != nil || string(kept) != "{pas du json" {
		t.Fatalf("summaries file = %q, %v, want kept as it was", kept, err)
	}
}

func excluding(config contracts.ConnectorConfig, domain string) contracts.ConnectorConfig {
	config.Settings = contracts.PluginConfig{Settings: map[string]string{settingExclude: domain}}
	return config
}

func digestsOnDisk(t *testing.T, config contracts.ConnectorConfig) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(instanceRoot(config), digestsName))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestAFailedErasureKeepsTheExcludedMessagesForTheNextPass(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	full := true
	refusals := 0
	files := disk.OSFiles()
	files.Remove = func(root *os.Root, name string) error {
		if full && filepath.Base(name) == digestsName {
			refusals++
			return errors.New("disk refuses")
		}
		return root.Remove(name)
	}
	connector, config := mailboxConfigWith(t, fake, "", files, time.Now)
	instance := builtFrom(t, connector, config, fake)
	fake.add(sentMail("s1", bankAddress, digestThread, base))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "s1", "Couvre la banque", "")

	hidden := excluding(config, "bank.example")
	if err := syncOnce(connector, hidden, fake); err == nil || refusals == 0 {
		t.Fatalf("sync = %v after %d refused removals, want the failure of the erasure", err, refusals)
	}
	if !slices.Contains(storedIDs(t, config), "s1") {
		t.Fatal("the excluded message left the store although its summary is still on disk")
	}
	full = false
	syncOK(t, connector, hidden, fake)
	if left := digestsOnDisk(t, config); left != "" {
		t.Fatalf("summaries = %q, want them erased by the next pass", left)
	}
	if slices.Contains(storedIDs(t, config), "s1") {
		t.Fatal("the excluded message is still stored after the next pass")
	}
}

func TestASummaryIsErasedWhenThePassAlsoRemovesTheExcludedMessage(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "", time.Now)
	fake.add(sentMail("s1", bankAddress, digestThread, base))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "s1", "Couvre la banque", "")

	fake.remove("s1")
	syncOK(t, connector, excluding(config, "bank.example"), fake)
	if left := digestsOnDisk(t, config); left != "" {
		t.Fatalf("summaries = %q, want none although the message left the service in the same pass", left)
	}
}

func TestASummaryIsWrittenAndRemovedOnlyFromAFolderOfItsMessage(t *testing.T) {
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", time.Now)
	fake.add(replyMail("d1", digestThread, friendAddress, syncWhen()))
	syncOK(t, connector, config, fake)
	values := map[string]string{paramID: "d1", paramSummary: "résumé"}
	refusals := []struct {
		folder string
		want   error
	}{{mailbox.FolderArchive, ErrNotInFolder}, {"absent", ErrUnknownFolder}}

	for _, refusal := range refusals {
		if _, err := instance.Run(context.Background(), operationDigest, editCall(t, config, refusal.folder, values)); !errors.Is(err, refusal.want) {
			t.Errorf("summary written from %s = %v, want %v", refusal.folder, err, refusal.want)
		}
	}
	if _, err := instance.Run(context.Background(), operationDigest, editCall(t, config, mailbox.FolderInbox, values)); err != nil {
		t.Fatal(err)
	}
	for _, refusal := range refusals {
		if _, err := instance.Run(context.Background(), operationDigestRemove, editCall(t, config, refusal.folder, values)); !errors.Is(err, refusal.want) {
			t.Errorf("summary removed from %s = %v, want %v", refusal.folder, err, refusal.want)
		}
	}
	if entries := digestListingOf(t, instance, config).Entries; len(entries) != 1 {
		t.Fatalf("entries = %+v, want the summary kept after the refused removals", entries)
	}
}

func TestAPassHidesAnOrphanSummaryAndTheNextWriteDropsIt(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", time.Now)
	fake.add(replyMail("c1", "thread-c", friendAddress, base))
	fake.add(replyMail("e1", "thread-e", friendAddress, base.Add(time.Minute)))
	syncOK(t, connector, config, fake)
	writeSummary(t, instance, config, "c1", "orphelin", "")

	fake.remove("c1")
	syncOK(t, connector, config, fake)
	if entries := digestListingOf(t, instance, config).Entries; len(entries) != 0 {
		t.Fatalf("entries = %+v, want the summary of a removed message hidden", entries)
	}
	if left := digestsOnDisk(t, config); !strings.Contains(left, "orphelin") {
		t.Fatalf("summaries = %q, want the pass to erase none", left)
	}
	writeSummary(t, instance, config, "e1", "gardé", "")
	if left := digestsOnDisk(t, config); strings.Contains(left, "orphelin") || !strings.Contains(left, "gardé") {
		t.Fatalf("summaries = %q, want only the one whose message is stored", left)
	}
}

func TestASummaryOfAnIMAPThreadGoesStaleWhenAReplyArrives(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "question", "Quand viens-tu ?"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	box := imapAccount(t, config, fakeIMAPPassword)
	id := bySubject(t, syncIMAP(t, box))["question"].ID

	written, err := digestOp(t.Context(), box, editCall(t, config, mailbox.FolderInbox, map[string]string{paramID: id, paramSummary: "Alice demande une date"}))
	if err != nil {
		t.Fatal(err)
	}
	if covered := decoded[digestChange](t, written.Data).Covered; covered != 1 {
		t.Fatalf("covered = %d messages, want 1", covered)
	}
	later := strings.Replace(fakeRawFrom("alice@example.test", "relance", "Alors ?"), "10:00:00", "11:00:00", 1)
	reply := "In-Reply-To: <question@example.test>\r\nReferences: <question@example.test>\r\n" + later
	fake.add(inbox, reply)
	syncIMAP(t, box)

	output, err := threadOp(t.Context(), box, editCall(t, config, mailbox.FolderInbox, map[string]string{paramID: id}))
	if err != nil {
		t.Fatal(err)
	}
	listing := decoded[threadListing](t, output.Data)
	if len(listing.Messages) != 2 || !strings.Contains(listing.Messages[1].Body, "Alors ?") {
		t.Fatalf("thread = %+v, want the question then the reply with its text", listing.Messages)
	}
	if listing.Digest == nil || !listing.Digest.Stale {
		t.Fatalf("digest = %+v, want a stale summary", listing.Digest)
	}
}

func TestConcurrentSummariesOfTwoThreadsAreBothKept(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	connector, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("c1", "thread-c", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("e1", "thread-e", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, connector, config, fake)

	var group sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"c1", "e1"} {
		call := editCall(t, config, mailbox.FolderAll, map[string]string{paramID: id, paramSummary: "résumé " + id})
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := instance.Run(context.Background(), operationDigest, call)
			errs <- err
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if entries := digestListingOf(t, instance, config).Entries; len(entries) != 2 {
		t.Fatalf("entries = %+v, want both summaries kept", entries)
	}
}

func TestTheThreadTextGivesTheSummaryThenEachMessageWithItsText(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := threadText(testView(t, threadListing{
		Messages:  []fullMessage{{summary: summary{Subject: "Plan", Date: when}, Body: "Voici le plan"}},
		Truncated: true, Total: 16,
		Digest: &digestView{Text: "En bref", Points: []string{"répondre"}, Written: when, Stale: true},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	at := 0
	for _, part := range []string{"mail.digest.state.stale", "En bref\n- répondre", "Subject", "Voici le plan", "mail.thread.truncated map[Shown:1 Total:16]"} {
		found := strings.Index(strings.ToLower(text[at:]), strings.ToLower(part))
		if found < 0 {
			t.Fatalf("thread text = %q, want %q after the first %d bytes", text, part, at)
		}
		at += found
	}
}

func TestTheSummariesTextMarksTheStaleOnesAndTheCut(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := digestsText(testView(t, digestsListing{
		Entries: []digestEntry{{ID: "a1", Subject: "Plan", Written: when, Stale: true}, {ID: "a2", Subject: "Devis", Written: when}},
		Total:   3, Truncated: true,
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "a1  mail.digest.state.stale map[]  2026-01-02T03:04:05Z  Plan\na2  mail.digest.state.current map[]  2026-01-02T03:04:05Z  Devis\nmail.digests.truncated map[Shown:2 Total:3]"
	if text != want {
		t.Fatalf("summaries text = %q, want %q", text, want)
	}
}
