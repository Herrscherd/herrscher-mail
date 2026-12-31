package mail

import (
	"context"
	"errors"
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

const triageName = "triage.json"

func decide(t *testing.T, instance *connector.Instance, config connector.Config, id, answer, reason string) error {
	t.Helper()
	_, err := instance.Run(context.Background(), operationTriage, editCall(t, config, mailbox.FolderInbox, map[string]string{paramID: id, paramAs: answer, paramReason: reason}))
	return err
}

func untriagedIDs(t *testing.T, instance *connector.Instance, config connector.Config) []string {
	t.Helper()
	output, err := instance.Run(context.Background(), operationUntriaged, editCall(t, config, mailbox.FolderAll, nil))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range decoded[untriagedListing](t, output.Data).Entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

func toReplyOf(t *testing.T, instance *connector.Instance, config connector.Config) toReplyListing {
	t.Helper()
	output, err := instance.Run(context.Background(), operationToReply, editCall(t, config, mailbox.FolderAll, nil))
	if err != nil {
		t.Fatal(err)
	}
	return decoded[toReplyListing](t, output.Data)
}

func toReplyIDs(t *testing.T, instance *connector.Instance, config connector.Config) []string {
	t.Helper()
	var ids []string
	for _, entry := range toReplyOf(t, instance, config).Entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

func TestUntriagedListsTheInboxWithoutADecisionNewestFirst(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	fake.add(replyMail("b1", "thread-b1", bankAddress, base.Add(3*time.Minute)))
	fake.add(sentMail("s1", friendAddress, "thread-s1", base.Add(4*time.Minute)))
	syncOK(t, conn, config, fake)

	if got := untriagedIDs(t, instance, config); !slices.Equal(got, []string{"u2", "u1"}) {
		t.Fatalf("untriaged = %q, want the two inbox messages newest first", got)
	}
	if err := decide(t, instance, config, "u2", mailbox.AnswerNone, ""); err != nil {
		t.Fatal(err)
	}
	if got := untriagedIDs(t, instance, config); !slices.Equal(got, []string{"u1"}) {
		t.Fatalf("untriaged after a decision = %q, want u1 alone", got)
	}
}

func TestATriageDecisionReplacesThePreviousOneAndRefusesBadOnes(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)

	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, "avant"); err != nil {
		t.Fatal(err)
	}
	if err := decide(t, instance, config, "u1", mailbox.AnswerNone, ""); err != nil {
		t.Fatal(err)
	}
	if ids := toReplyIDs(t, instance, config); len(ids) != 0 {
		t.Fatalf("to-reply = %q, want none once the decision says none", ids)
	}
	refusals := map[string]struct {
		id, answer, reason string
		want               error
	}{
		"unknown answer":        {id: "u1", answer: "maybe", want: ErrBadTriage},
		"reason on two lines":   {id: "u1", answer: mailbox.AnswerReply, reason: "a\nb", want: ErrBadTriage},
		"reason with a control": {id: "u1", answer: mailbox.AnswerReply, reason: "a\x1b[2Jb", want: ErrBadTriage},
		"reason too long":       {id: "u1", answer: mailbox.AnswerReply, reason: strings.Repeat("x", mailbox.MaxPointBytes+1), want: ErrBadTriage},
		"absent message":        {id: "absent", answer: mailbox.AnswerReply, want: ErrNoMessage},
		"malformed identifier":  {id: "../u1", answer: mailbox.AnswerReply, want: ErrNoMessage},
	}
	for name, refusal := range refusals {
		if err := decide(t, instance, config, refusal.id, refusal.answer, refusal.reason); !errors.Is(err, refusal.want) {
			t.Fatalf("%s: error = %v, want %v", name, err, refusal.want)
		}
	}
	if ids := toReplyIDs(t, instance, config); len(ids) != 0 {
		t.Fatalf("to-reply after the refusals = %q, want the decision unchanged", ids)
	}
}

func TestAnExcludedDecisionLeavesEveryTriageOperationAtOnce(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, _ := digestMailbox(t, fake, "", followClock(&now))
	fake.add(replyMail("c1", "thread-c", bankAddress, base.Add(time.Minute)))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, builtFrom(t, conn, config, fake), config, "c1", mailbox.AnswerReply, "devis"); err != nil {
		t.Fatal(err)
	}

	hidden := excludingTheBank(config)
	excluding := builtFrom(t, conn, hidden, fake)
	if ids := toReplyIDs(t, excluding, hidden); len(ids) != 0 {
		t.Fatalf("to-reply = %q, want no excluded message before the next pass", ids)
	}
	if ids := untriagedIDs(t, excluding, hidden); !slices.Equal(ids, []string{"u1"}) {
		t.Fatalf("untriaged = %q, want u1 alone", ids)
	}
	if err := decide(t, excluding, hidden, "c1", mailbox.AnswerNone, ""); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("decision on an excluded message error = %v, want ErrNoMessage", err)
	}
	syncOK(t, conn, hidden, fake)
	if ids := toReplyIDs(t, excluding, hidden); len(ids) != 0 {
		t.Fatalf("to-reply after the pass = %q, want none", ids)
	}
	if _, err := os.Stat(triageFileOf(config)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("decisions file stat = %v, want the excluded decision erased by the pass", err)
	}
}

func TestToReplyListsTheOwedRepliesOldestFirstWithTheirAgeAndReason(t *testing.T) {
	base := syncWhen()
	now := base.Add(50 * time.Hour)
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	fake.add(replyMail("u3", "thread-u3", friendAddress, base.Add(3*time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, instance, config, "u2", mailbox.AnswerReply, "rappel client"); err != nil {
		t.Fatal(err)
	}
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, "devis"); err != nil {
		t.Fatal(err)
	}
	if err := decide(t, instance, config, "u3", mailbox.AnswerNone, ""); err != nil {
		t.Fatal(err)
	}

	listing := toReplyOf(t, instance, config)
	if len(listing.Entries) != 2 || listing.Entries[0].ID != "u1" || listing.Entries[1].ID != "u2" {
		t.Fatalf("to-reply = %+v, want u1 then u2", listing.Entries)
	}
	if listing.Entries[0].Reason != "devis" || listing.Entries[1].Reason != "rappel client" {
		t.Fatalf("reasons = %q and %q, want the reason of each decision", listing.Entries[0].Reason, listing.Entries[1].Reason)
	}
	if listing.Entries[0].Age != "49h" || listing.Entries[1].Age != "49h" {
		t.Fatalf("ages = %q and %q, want 49h each", listing.Entries[0].Age, listing.Entries[1].Age)
	}
}

func TestAReplyOfTheBoxAnswersItButAThirdPartysDoesNot(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-r", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, ""); err != nil {
		t.Fatal(err)
	}

	fake.add(replyMail("t2", "thread-r", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	if ids := toReplyIDs(t, instance, config); !slices.Equal(ids, []string{"u1"}) {
		t.Fatalf("to-reply after a third party reply = %q, want u1 still owed", ids)
	}

	fake.add(sentMail("s3", friendAddress, "thread-r", base.Add(3*time.Minute)))
	syncOK(t, conn, config, fake)
	if ids := toReplyIDs(t, instance, config); len(ids) != 0 {
		t.Fatalf("to-reply after the box replied = %q, want none", ids)
	}

	fake.remove("s3")
	syncOK(t, conn, config, fake)
	if ids := toReplyIDs(t, instance, config); !slices.Equal(ids, []string{"u1"}) {
		t.Fatalf("to-reply once the reply is gone = %q, want the decision kept and u1 owed again", ids)
	}
}

func TestAReplyFromAnAliasOfTheBoxAnswersTheMessage(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	useAliasAddress(fake)
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-a", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, ""); err != nil {
		t.Fatal(err)
	}

	sent := sentMail("s2", friendAddress, "thread-a", base.Add(2*time.Minute))
	setHeader(&sent, "From", aliasAddress)
	fake.add(sent)
	syncOK(t, conn, config, fake)
	if ids := toReplyIDs(t, instance, config); len(ids) != 0 {
		t.Fatalf("to-reply after an alias replied = %q, want none", ids)
	}
}

func TestAnIMAPMoveWithCopyUIDKeepsTheDecision(t *testing.T) {
	box := newCarryBox(t)
	id := box.message.ID
	if err := triageOpFor(t, box, id, mailbox.AnswerReply, "déplacé"); err != nil {
		t.Fatal(err)
	}
	if err := box.archive(t, id); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	output, err := toReplyOp(t.Context(), box.a, editCall(t, box.config, mailbox.FolderAll, nil))
	if err != nil {
		t.Fatal(err)
	}
	entries := decoded[toReplyListing](t, output.Data).Entries
	if len(entries) != 1 || entries[0].ID != id || entries[0].Reason != "déplacé" {
		t.Fatalf("to-reply after the move = %+v, want %s with its reason", entries, id)
	}
}

func triageOpFor(t *testing.T, box carryBox, id, answer, reason string) error {
	t.Helper()
	_, err := triageOp(t.Context(), box.a, editCall(t, box.config, mailbox.FolderInbox, map[string]string{paramID: id, paramAs: answer, paramReason: reason}))
	return err
}

func triageFileOf(config connector.Config) string {
	return filepath.Join(config.Dir, config.Instance.String(), triageName)
}

func TestAnUnreadableDecisionsFileIsKeptAndReportedWhileThePassGoesOn(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := os.WriteFile(triageFileOf(config), []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := instance.Run(context.Background(), operationUntriaged, editCall(t, config, mailbox.FolderAll, nil)); !errors.Is(err, ErrTriageUnreadable) {
		t.Fatalf("untriaged error = %v, want ErrTriageUnreadable", err)
	}
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, ""); !errors.Is(err, ErrTriageUnreadable) {
		t.Fatalf("triage error = %v, want ErrTriageUnreadable", err)
	}
	if _, err := instance.Run(context.Background(), operationToReply, editCall(t, config, mailbox.FolderAll, nil)); !errors.Is(err, ErrTriageUnreadable) {
		t.Fatalf("to-reply error = %v, want ErrTriageUnreadable", err)
	}
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	if err := syncWith(conn, config, fake); !errors.Is(err, ErrTriageUnreadable) {
		t.Fatalf("sync error = %v, want ErrTriageUnreadable reported", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(triageFileOf(config)), "messages", "u2.json")); err != nil {
		t.Fatalf("message u2 = %v, want the pass to store it", err)
	}
	kept, err := os.ReadFile(triageFileOf(config))
	if err != nil || string(kept) != "{pas du json" {
		t.Fatalf("file after refused operations = %q, %v, want it kept as it was", kept, err)
	}
}

func TestConcurrentDecisionsOnTwoMessagesAreBothKept(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)

	var group sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"u1", "u2"} {
		call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramID: id, paramAs: mailbox.AnswerReply})
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := instance.Run(context.Background(), operationTriage, call)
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
	if ids := toReplyIDs(t, instance, config); len(ids) != 2 {
		t.Fatalf("to-reply = %q, want both decisions kept", ids)
	}
}

func TestNoTriageOperationTouchesTheServer(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(sentMail("s1", friendAddress, "thread-u1", base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)

	before := fake.requestCount()
	untriagedIDs(t, instance, config)
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, "devis"); err != nil {
		t.Fatal(err)
	}
	toReplyIDs(t, instance, config)
	if _, err := instance.Run(context.Background(), operationDays, editCall(t, config, mailbox.FolderAll, nil)); err != nil {
		t.Fatal(err)
	}
	if after := fake.requestCount(); after != before {
		t.Fatalf("requests to the server went from %d to %d, want none from the triage operations", before, after)
	}
}

func TestAFailedSyncKeepsEveryDecision(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, instance, config, "u1", mailbox.AnswerReply, "devis"); err != nil {
		t.Fatal(err)
	}

	now = base.Add(time.Hour)
	if err := conn.Sync(context.Background(), config, tokenSecrets{token: "wrong"}); err == nil {
		t.Fatal("a sync with a refused token succeeded")
	}
	if ids := toReplyIDs(t, instance, config); !slices.Equal(ids, []string{"u1"}) {
		t.Fatalf("to-reply after the failed sync = %q, want u1 still owed", ids)
	}
}

func TestAnEvictionKeepsTheDecisionOfAMessageThatStaysVisible(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	fake.add(replyMail("old", "thread-old", friendAddress, base))
	fake.add(replyMail("new", "thread-new", friendAddress, base.Add(time.Hour)))
	a := evictionAccount(t, fake, followClock(&now), 1)
	if err := a.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := triageOp(t.Context(), a, editCall(t, connector.Config{}, mailbox.FolderInbox, map[string]string{paramID: "new", paramAs: mailbox.AnswerNone})); err != nil {
		t.Fatal(err)
	}
	fake.add(replyMail("newer", "thread-newer", friendAddress, base.Add(2*time.Hour)))
	if err := a.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if hasMessage(lib.List(), "new") {
		t.Fatal("message new is still stored, want it evicted by the newer one")
	}
	if !hasMessage(lib.List(), "newer") {
		t.Fatal("message newer was evicted, want it kept")
	}
	set, err := lib.Triage()
	if err != nil {
		t.Fatal(err)
	}
	if _, found := set.Find("new"); !found {
		t.Fatal("the decision on the evicted message was dropped by the eviction pass, want it kept until a later write")
	}
}

func TestAPassNeverEvictsAMessageThatWaitsForAReply(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	for index, id := range []string{"e1", "e2", "e3"} {
		fake.add(replyMail(id, "thread-"+id, friendAddress, base.Add(time.Duration(index+1)*time.Minute)))
	}
	a := evictionAccount(t, fake, followClock(&now), 3)
	syncAt(t, a, &now, base.Add(4*time.Minute))
	call := editCall(t, connector.Config{}, mailbox.FolderInbox, map[string]string{paramID: "e1", paramAs: mailbox.AnswerReply})
	if _, err := triageOp(t.Context(), a, call); err != nil {
		t.Fatal(err)
	}
	a.capacity = 2
	syncAt(t, a, &now, base.Add(5*time.Minute))
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if !lib.Has("e1") || lib.Has("e2") {
		t.Fatalf("e1 stored %v, e2 stored %v, want the message to answer kept and the next oldest evicted", lib.Has("e1"), lib.Has("e2"))
	}

	fake.add(sentMail("s4", friendAddress, "thread-e1", base.Add(6*time.Minute)))
	syncAt(t, a, &now, base.Add(7*time.Minute))
	if lib, err = a.openLibrary(); err != nil {
		t.Fatal(err)
	}
	if lib.Has("e1") {
		t.Fatal("e1 is still stored, want it evicted once the box answered it")
	}
}

func TestADecisionIsErasedWhenItsExcludedMessageHasAlreadyLeftTheStore(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "", followClock(&now))
	fake.add(replyMail("c1", "thread-c", bankAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := decide(t, instance, config, "c1", mailbox.AnswerReply, "devis"); err != nil {
		t.Fatal(err)
	}
	fake.remove("c1")
	syncOK(t, conn, config, fake)
	if _, err := os.Stat(triageFileOf(config)); err != nil {
		t.Fatalf("decisions file stat = %v, want no pass to erase a decision before the exclusion", err)
	}
	syncOK(t, conn, excludingTheBank(config), fake)
	if _, err := os.Stat(triageFileOf(config)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("decisions file stat = %v, want the decision erased", err)
	}
}

func TestAMessageTheBoxSentIsNotTriaged(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(sentMail("s1", friendAddress, "thread-s", base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	call := editCall(t, config, mailbox.FolderAll, map[string]string{paramID: "s1", paramAs: mailbox.AnswerReply})
	if _, err := instance.Run(context.Background(), operationTriage, call); !errors.Is(err, ErrNotReceived) {
		t.Fatalf("decision on a sent message error = %v, want ErrNotReceived", err)
	}
}

func TestTheAgeOfAMessageWithoutADateIsLeftOut(t *testing.T) {
	now := syncWhen()
	if got := ageLabel(now, time.Time{}); got != "" {
		t.Fatalf("age without a date = %q, want none", got)
	}
	if got := ageLabel(now, now.Add(-90*time.Minute)); got != "1h" {
		t.Fatalf("age = %q, want 1h", got)
	}
}
