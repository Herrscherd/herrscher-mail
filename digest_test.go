package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const digestThread = "thread-d"

func digestMailbox(t *testing.T, fake *fakeGmail, excluded string, clock func() time.Time) (*contracts.Connector, contracts.ConnectorConfig, *contracts.ConnectorInstance) {
	t.Helper()
	connector, config := mailboxConfigWith(t, fake, excluded, disk.OSFiles(), clock)
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return connector, config, instance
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
	fake.add(replyMail("d1", digestThread, friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("d2", digestThread, friendAddress, base.Add(2*time.Minute)))
	syncOK(t, connector, config, fake)

	writeSummary(t, instance, config, "d2", "  Le point de la semaine  ", "premier\n\n  deuxième  ")
	listing, err := threadOf(t, instance, config, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Messages) != 2 || listing.Messages[0].ID != "d1" || listing.Messages[1].ID != "d2" {
		t.Fatalf("thread = %+v, want d1 then d2", listing.Messages)
	}
	if listing.Digest == nil || listing.Digest.Stale || listing.Digest.Text != "Le point de la semaine" {
		t.Fatalf("digest = %+v, want a current summary with trimmed text", listing.Digest)
	}
	if got := listing.Digest.Points; len(got) != 2 || got[1] != "deuxième" {
		t.Fatalf("points = %q, want the two non-blank lines", got)
	}

	fake.add(replyMail("d3", digestThread, friendAddress, base.Add(3*time.Minute)))
	syncOK(t, connector, config, fake)
	listing, err = threadOf(t, instance, config, "d3")
	if err != nil {
		t.Fatal(err)
	}
	if listing.Digest == nil || !listing.Digest.Stale {
		t.Fatalf("digest = %+v, want a stale summary once d3 arrives", listing.Digest)
	}
	entries := digestListingOf(t, instance, config).Entries
	if len(entries) != 1 || entries[0].ID != "d2" || !entries[0].Stale || entries[0].Subject != "Re: relance" {
		t.Fatalf("entries = %+v, want the stale summary of d2", entries)
	}

	writeSummary(t, instance, config, "d3", "À jour", "")
	entries = digestListingOf(t, instance, config).Entries
	if len(entries) != 1 || entries[0].ID != "d3" || entries[0].Stale {
		t.Fatalf("entries = %+v, want one current summary on d3 replacing the previous one", entries)
	}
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

	listing, err := threadOf(t, instance, config, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Messages) != 1 || listing.Digest == nil || listing.Digest.Stale {
		t.Fatalf("thread = %+v, want d1 alone with its current summary", listing)
	}
	if _, err := threadOf(t, instance, config, "b1"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("thread of an excluded message error = %v, want ErrNoMessage", err)
	}
	if _, err := instance.Run(context.Background(), operationRead, editCall(t, config, mailbox.FolderAll, map[string]string{paramID: "b1"})); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("read of the same excluded message error = %v, want ErrNoMessage", err)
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

	listing, err := threadOf(t, instance, config, messageIDAt(0))
	if err != nil {
		t.Fatal(err)
	}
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

func TestTidyErasesASummaryCoveringAMessageThatBecomesExcluded(t *testing.T) {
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

	excluding := contracts.ConnectorConfig{
		Instance: config.Instance, Kind: config.Kind, Dir: config.Dir,
		Settings: contracts.PluginConfig{Settings: map[string]string{settingExclude: "bank.example"}},
	}
	excludingInstance, err := connector.Build(context.Background(), excluding, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := excludingInstance.Close(); err != nil {
			t.Error(err)
		}
	})
	syncOK(t, connector, excluding, fake)
	if listing := digestListingOf(t, excludingInstance, excluding); len(listing.Entries) != 0 {
		t.Fatalf("entries = %+v, want the summary erased by tidy", listing.Entries)
	}
	if _, err := os.Stat(filepath.Join(config.Dir, config.Instance.String(), "digests.json")); !errors.Is(err, os.ErrNotExist) {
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
	path := filepath.Join(config.Dir, config.Instance.String(), "digests.json")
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
