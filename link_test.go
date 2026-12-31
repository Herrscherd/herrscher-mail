package mail

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

const (
	linksName    = "links.json"
	linkThread   = "thread-l"
	linkSession1 = "session-1"
)

func linkMailbox(t *testing.T, fake *fakeGmail, excluded string) (*connector.Connector, connector.Config, *connector.Instance) {
	t.Helper()
	now := syncWhen()
	return digestMailbox(t, fake, excluded, followClock(&now))
}

func runLink(t *testing.T, instance *connector.Instance, config connector.Config, operation, id, kind, target string) (connector.OperationOutput, error) {
	t.Helper()
	return runDigestOp(t, instance, config, operation, map[string]string{paramID: id, paramType: kind, paramTarget: target})
}

func linksListingOf(t *testing.T, instance *connector.Instance, config connector.Config, values map[string]string) linksListing {
	t.Helper()
	output, err := runDigestOp(t, instance, config, operationLinks, values)
	if err != nil {
		t.Fatal(err)
	}
	return decoded[linksListing](t, output.Data)
}

func linksOnDisk(t *testing.T, config connector.Config) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(instanceRoot(config), linksName))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func linkedMessages(t *testing.T, config connector.Config) []string {
	t.Helper()
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Links()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, link := range set {
		ids = append(ids, link.Message)
	}
	return ids
}

func TestALinkRelatesAMessageToATargetAndUnlinkRemovesIt(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)

	output, err := runLink(t, instance, config, operationLink, "l1", linkSession, linkSession1)
	if err != nil {
		t.Fatal(err)
	}
	if change := decoded[linkChange](t, output.Data); !change.Added || change.Target != linkSession1 {
		t.Fatalf("change = %+v, want the link added", change)
	}
	output, err = runLink(t, instance, config, operationLink, "l1", linkSession, linkSession1)
	if err != nil {
		t.Fatalf("second link error = %v, want none", err)
	}
	if decoded[linkChange](t, output.Data).Added {
		t.Fatal("the same link set twice reports Added, want no duplicate")
	}
	if listing := linksListingOf(t, instance, config, nil); len(listing.Entries) != 1 || listing.Entries[0].Subject != "Re: relance" {
		t.Fatalf("links = %+v, want one link with the subject of its message", listing)
	}
	if listing := linksListingOf(t, instance, config, map[string]string{paramType: linkIssue}); len(listing.Entries) != 0 {
		t.Fatalf("links of type issue = %+v, want none", listing.Entries)
	}

	wantSessionShown(t, instance, config, "l1")

	if _, err := runLink(t, instance, config, operationUnlink, "l1", linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	if _, err := runLink(t, instance, config, operationUnlink, "l1", linkSession, linkSession1); !errors.Is(err, ErrNoLink) {
		t.Fatalf("unlink of an absent link error = %v, want ErrNoLink", err)
	}
	if listing := linksListingOf(t, instance, config, nil); len(listing.Entries) != 0 {
		t.Fatalf("links = %+v, want none after the unlink", listing.Entries)
	}
	if left := linksOnDisk(t, config); left != "" {
		t.Fatalf("links file = %q, want it removed when empty", left)
	}
}

func wantSessionShown(t *testing.T, instance *connector.Instance, config connector.Config, id string) {
	t.Helper()
	read, err := instance.Run(context.Background(), operationRead, editCall(t, config, mailbox.FolderAll, map[string]string{paramID: id}))
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[fullMessage](t, read.Data).Links; len(got) != 1 || got[0].Target != linkSession1 {
		t.Fatalf("read links = %+v, want the session", got)
	}
	if got := mustThreadOf(t, instance, config, id).Messages[0].Links; len(got) != 1 {
		t.Fatalf("thread links = %+v, want the session", got)
	}
}

func TestTheListingGivesTheNewestLinksFirstAndFiltersThem(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	fake.add(replyMail("l2", linkThread, friendAddress, syncWhen().Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	for _, step := range [][3]string{{"l1", linkSession, linkSession1}, {"l2", linkIssue, "owner/repo#4"}, {"l2", linkSession, linkSession1}} {
		if _, err := runLink(t, instance, config, operationLink, step[0], step[1], step[2]); err != nil {
			t.Fatal(err)
		}
	}

	all := linksListingOf(t, instance, config, nil)
	if len(all.Entries) != 3 || all.Entries[0].Type != linkSession || all.Entries[0].ID != "l2" || all.Entries[2].ID != "l1" {
		t.Fatalf("entries = %+v, want the newest link first", all.Entries)
	}
	if got := linksListingOf(t, instance, config, map[string]string{paramType: linkSession}); len(got.Entries) != 2 {
		t.Fatalf("sessions = %+v, want two", got.Entries)
	}
	if got := linksListingOf(t, instance, config, map[string]string{paramType: linkIssue, paramTarget: "https://github.com/owner/repo/pull/4"}); len(got.Entries) != 1 || got.Entries[0].ID != "l2" {
		t.Fatalf("issue owner/repo#4 = %+v, want l2 alone, the address being read in its form", got.Entries)
	}
	if _, err := runDigestOp(t, instance, config, operationLinks, map[string]string{paramTarget: linkSession1}); !errors.Is(err, ErrLinkTypeNeeded) {
		t.Fatalf("target without type error = %v, want ErrLinkTypeNeeded", err)
	}
}

func TestTheTargetOfALinkIsNormalizedAndAnInvalidOneIsRefused(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)

	output, err := runLink(t, instance, config, operationLink, "l1", linkIssue, "https://github.com/owner/repo/issues/012")
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[linkChange](t, output.Data).Target; got != "owner/repo#12" {
		t.Fatalf("target = %q, want the short form", got)
	}
	for _, refusal := range []struct {
		kind, target string
		want         error
	}{
		{linkSession, "two words", ErrBadSessionLink},
		{linkIssue, "owner/repo", ErrBadIssueLink},
		{linkEvent, "work:", ErrBadEventLink},
		{linkDrive, "main:../secret", ErrBadDriveLink},
		{linkProject, "bad\x07name", ErrBadProjectLink},
		{"ticket", "x", ErrBadLinkType},
	} {
		if _, err := runLink(t, instance, config, operationLink, "l1", refusal.kind, refusal.target); !errors.Is(err, refusal.want) {
			t.Errorf("link %s %q error = %v, want %v", refusal.kind, refusal.target, err, refusal.want)
		}
	}
}

func TestATargetNeverAppearsInAnError(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)
	const probe = "PROBETARGET"
	refused := []string{
		probe + " with a space",
		strings.Repeat(probe, 60),
	}
	for _, target := range refused {
		_, err := runLink(t, instance, config, operationLink, "l1", linkSession, target)
		if err == nil {
			t.Fatalf("link %q accepted, want a refusal", target[:20])
		}
		if strings.Contains(err.Error(), probe) {
			t.Fatalf("error %q names the target", err)
		}
		if params := errorParams(err); strings.Contains(strings.Join(paramStrings(params), " "), probe) {
			t.Fatalf("error params %v name the target", params)
		}
	}
	if _, err := runDigestOp(t, instance, config, operationLinks, map[string]string{paramType: linkSession, paramTarget: probe + " x"}); err == nil || strings.Contains(err.Error(), probe) {
		t.Fatalf("listing error = %v, want a refusal that does not name the target", err)
	}
}

func errorParams(err error) map[string]any {
	type keyed interface{ MessageParams() map[string]any }
	var found keyed
	if errors.As(err, &found) {
		return found.MessageParams()
	}
	return nil
}

func paramStrings(params map[string]any) []string {
	var values []string
	for _, value := range params {
		if text, ok := value.(string); ok {
			values = append(values, text)
		}
	}
	return values
}

func TestTheBoundsRefuseTheTwentyFirstLinkOfAMessageAndTheTwoThousandFirstOfTheBox(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)

	for index := range mailbox.MaxLinksPerMessage {
		if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, "s"+strings.Repeat("x", index)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, "one-more"); !errors.Is(err, ErrTooManyLinks) {
		t.Fatalf("link past the message bound error = %v, want ErrTooManyLinks", err)
	}
	if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, strings.Repeat("y", mailbox.MaxLinkTargetBytes+1)); !errors.Is(err, ErrLinkTooLarge) {
		t.Fatalf("link over the byte bound error = %v, want ErrLinkTooLarge", err)
	}

	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	full := make(mailbox.LinkSet, 0, mailbox.MaxLinksPerBox)
	for index := range mailbox.MaxLinksPerBox {
		full = append(full, mailbox.Link{Message: "l1", Type: linkProject, Target: "p" + strings.Repeat("z", index%7) + string(rune('a'+index%26)) + strings.Repeat("q", index/26)})
	}
	if err := lib.SaveLinks(full); err != nil {
		t.Fatal(err)
	}
	if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, "box-full"); !errors.Is(err, ErrLinksFull) {
		t.Fatalf("link past the box bound error = %v, want ErrLinksFull", err)
	}
	if listing := linksListingOf(t, instance, config, map[string]string{paramType: linkProject}); listing.Total != mailbox.MaxLinksPerBox {
		t.Fatalf("total = %d, want the stored links counted", listing.Total)
	}
}

func TestAnExcludedMessageIsAnsweredAsAbsentAndItsLinksAreErased(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	fake.add(sentMail("l2", bankAddress, linkThread, syncWhen().Add(2*time.Minute)))
	fake.add(sentMail("l3", bankAddress, "thread-gone", syncWhen().Add(3*time.Minute)))
	syncOK(t, conn, config, fake)
	for _, id := range []string{"l2", "l3"} {
		if _, err := runLink(t, instance, config, operationLink, id, linkSession, linkSession1); err != nil {
			t.Fatal(err)
		}
	}
	fake.remove("l3")
	syncOK(t, conn, config, fake)
	if slices.Contains(storedIDs(t, config), "l3") || !slices.Contains(linkedMessages(t, config), "l3") {
		t.Fatal("want l3 gone from the store and its link still on disk before the exclusion")
	}

	hidden := excludingTheBank(config)
	excluding := builtFrom(t, conn, hidden, fake)
	if _, err := runLink(t, excluding, hidden, operationLink, "l2", linkIssue, "owner/repo#1"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("link of an excluded message error = %v, want ErrNoMessage", err)
	}
	if _, err := runLink(t, excluding, hidden, operationUnlink, "l2", linkSession, linkSession1); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("unlink of an excluded message error = %v, want ErrNoMessage", err)
	}
	if listing := linksListingOf(t, excluding, hidden, nil); len(listing.Entries) != 0 || listing.Total != 0 {
		t.Fatalf("links = %+v, want no link of an excluded message shown", listing)
	}
	if _, err := excluding.Run(context.Background(), operationRead, editCall(t, hidden, mailbox.FolderAll, map[string]string{paramID: "l2"})); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("read of an excluded message error = %v, want ErrNoMessage", err)
	}

	syncOK(t, conn, hidden, fake)
	if got := linkedMessages(t, config); len(got) != 0 {
		t.Fatalf("linked messages = %v, want both links of the excluded domain erased, the one that had left the store included", got)
	}
}

func TestAFailedSyncErasesNoLinkOfAMessageThatIsNotExcluded(t *testing.T) {
	fake := newFakeGmail()
	now := syncWhen()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("l1", linkThread, friendAddress, now.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	before := linksOnDisk(t, config)
	fake.failRequests(1, failure{status: http.StatusForbidden, times: 1})
	if err := syncOnce(conn, config, fake); err == nil {
		t.Fatal("sync error = nil, want the refused request")
	}
	if after := linksOnDisk(t, config); after != before {
		t.Fatalf("links file = %q after a failed sync, want %q", after, before)
	}
}

func TestAnUnreadableLinksFileIsReportedByEachPassAndKept(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)
	path := filepath.Join(instanceRoot(config), linksName)
	if err := os.WriteFile(path, []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake.add(replyMail("l2", linkThread, friendAddress, syncWhen().Add(2*time.Minute)))
	if err := syncOnce(conn, config, fake); !errors.Is(err, ErrLinksUnreadable) {
		t.Fatalf("sync error = %v, want ErrLinksUnreadable", err)
	}
	if !slices.Contains(storedIDs(t, config), "l2") {
		t.Fatal("the pass stopped: l2 is not stored")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{pas du json" {
		t.Fatalf("links file = %q, %v, want it kept as it is", raw, err)
	}
	if _, err := runLink(t, instance, config, operationLink, "l1", linkIssue, "owner/repo#2"); !errors.Is(err, ErrLinksUnreadable) {
		t.Fatalf("link error = %v, want ErrLinksUnreadable", err)
	}
	if _, err := runDigestOp(t, instance, config, operationLinks, nil); !errors.Is(err, ErrLinksUnreadable) {
		t.Fatalf("links error = %v, want ErrLinksUnreadable", err)
	}
	output, err := instance.Run(context.Background(), operationRead, editCall(t, config, mailbox.FolderAll, map[string]string{paramID: "l1"}))
	if err != nil {
		t.Fatalf("read = %v, want the message shown", err)
	}
	if view := decoded[fullMessage](t, output.Data); view.ID != "l1" || !view.LinksUnreadable {
		t.Fatalf("read = %+v, want l1 with its links said unreadable", view)
	}
	if listing := mustThreadOf(t, instance, config, "l1"); len(listing.Messages) == 0 || !listing.Messages[0].LinksUnreadable {
		t.Fatalf("thread = %+v, want its messages with their links said unreadable", listing.Messages)
	}
}

func TestConcurrentLinksOfOneMessageAreAllKept(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	syncOK(t, conn, config, fake)

	const count = 12
	var group sync.WaitGroup
	errs := make(chan error, count)
	for index := range count {
		call := editCall(t, config, mailbox.FolderAll, map[string]string{paramID: "l1", paramType: linkProject, paramTarget: "projet " + messageIDAt(index)})
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := instance.Run(context.Background(), operationLink, call)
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
	if listing := linksListingOf(t, instance, config, nil); len(listing.Entries) != count {
		t.Fatalf("links = %d, want the %d set at once", len(listing.Entries), count)
	}
}

func TestAWriteDropsTheLinksOfMessagesThatLeftTheStore(t *testing.T) {
	fake := newFakeGmail()
	conn, config, instance := linkMailbox(t, fake, "bank.example")
	fake.add(replyMail("l1", linkThread, friendAddress, syncWhen().Add(time.Minute)))
	fake.add(replyMail("l2", linkThread, friendAddress, syncWhen().Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	if _, err := runLink(t, instance, config, operationLink, "l2", linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	fake.remove("l2")
	syncOK(t, conn, config, fake)
	syncOK(t, conn, config, fake)
	if slices.Contains(storedIDs(t, config), "l2") || !slices.Contains(linkedMessages(t, config), "l2") {
		t.Fatal("want l2 gone from the store and its link still on disk after the passes")
	}
	if _, err := runLink(t, instance, config, operationLink, "l1", linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	if got := linkedMessages(t, config); !slices.Equal(got, []string{"l1"}) {
		t.Fatalf("linked messages = %v, want the next write to drop l2", got)
	}
}

func TestTheLinksTextGivesEachLinkAndTheCut(t *testing.T) {
	text, err := linksText(testView(t, linksListing{
		Entries:   []linkEntry{{ID: "l2", Type: linkIssue, Target: "owner/repo#4", Subject: "Re: relance"}},
		Truncated: true,
		Total:     3,
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "l2  issue  owner/repo#4  Re: relance") || !strings.Contains(text, keyLinksCut) || !strings.Contains(text, "Total:3") {
		t.Fatalf("text = %q, want the link and the cut", text)
	}
	empty, err := linksText(testView(t, linksListing{Entries: []linkEntry{}}, nil))
	if err != nil || !strings.Contains(empty, keyLinksEmpty) {
		t.Fatalf("empty text = %q, %v, want the empty line", empty, err)
	}
}

func TestNothingIsEvictedAndMailIsStillReadWhileTheLinksCannotBeRead(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	for index, id := range []string{"e1", "e2", "e3"} {
		fake.add(replyMail(id, linkThread, friendAddress, base.Add(time.Duration(index+1)*time.Minute)))
	}
	a := evictionAccount(t, fake, followClock(&now), 3)
	syncAt(t, a, &now, base.Add(4*time.Minute))
	if err := os.Mkdir(filepath.Join(a.root, linksName), 0o700); err != nil {
		t.Fatal(err)
	}
	a.capacity = 2
	now = base.Add(10 * time.Minute)
	if err := a.sync(t.Context()); !errors.Is(err, ErrLinksUnreadable) {
		t.Fatalf("sync = %v, want ErrLinksUnreadable", err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if lib.Count() != 3 {
		t.Fatalf("stored = %d, want nothing evicted", lib.Count())
	}
	output, err := read(t.Context(), a, editCall(t, connector.Config{}, mailbox.FolderAll, map[string]string{paramID: "e1"}))
	if err != nil || !decoded[fullMessage](t, output.Data).LinksUnreadable {
		t.Fatalf("read = %+v, %v, want the message with its links said unreadable", output.Data, err)
	}
}

func TestAPassNeverEvictsALinkedMessage(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	for index, id := range []string{"e1", "e2", "e3"} {
		fake.add(replyMail(id, linkThread, friendAddress, base.Add(time.Duration(index+1)*time.Minute)))
	}
	a := evictionAccount(t, fake, followClock(&now), 3)
	syncAt(t, a, &now, base.Add(4*time.Minute))
	call := editCall(t, connector.Config{}, mailbox.FolderAll, map[string]string{paramID: "e1", paramType: linkSession, paramTarget: linkSession1})
	if _, err := linkOp(t.Context(), a, call); err != nil {
		t.Fatal(err)
	}
	a.capacity = 2
	syncAt(t, a, &now, base.Add(5*time.Minute))

	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if !lib.Has("e1") || lib.Has("e2") {
		t.Fatalf("e1 stored %v, e2 stored %v, want the linked message kept and the next oldest evicted", lib.Has("e1"), lib.Has("e2"))
	}
	call = editCall(t, connector.Config{}, mailbox.FolderAll, map[string]string{paramID: "e3", paramType: linkSession, paramTarget: linkSession1})
	if _, err = linkOp(t.Context(), a, call); err != nil {
		t.Fatal(err)
	}
	set, err := lib.Links()
	if err != nil || len(set.Of("e1")) != 1 {
		t.Fatalf("links of e1 = %d, %v, want its link kept by a later write", len(set.Of("e1")), err)
	}
}
