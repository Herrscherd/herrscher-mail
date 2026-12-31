package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

const daysName = "days.json"

func writeDay(t *testing.T, instance *connector.Instance, config connector.Config, day, ids, text string) error {
	t.Helper()
	_, err := instance.Run(context.Background(), operationDayWrite, editCall(t, config, mailbox.FolderAll, map[string]string{paramDay: day, paramIDs: ids, paramText: text}))
	return err
}

func daysOf(t *testing.T, instance *connector.Instance, config connector.Config) []dayEntry {
	t.Helper()
	output, err := instance.Run(context.Background(), operationDays, editCall(t, config, mailbox.FolderAll, nil))
	if err != nil {
		t.Fatal(err)
	}
	return decoded[daysListing](t, output.Data).Entries
}

func daysFileOf(config connector.Config) string {
	return filepath.Join(config.Dir, config.Instance.String(), daysName)
}

func TestADaySummaryCoversItsMessagesAndANewOneReplacesTheDay(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)

	if err := writeDay(t, instance, config, "2026-12-30", "u1, u2", "  Deux échanges  "); err != nil {
		t.Fatal(err)
	}
	entries := daysOf(t, instance, config)
	if len(entries) != 1 || entries[0].Day != "2026-12-30" || entries[0].Text != "Deux échanges" || entries[0].Covered != 2 {
		t.Fatalf("days = %+v, want one summary of two messages with its trimmed text", entries)
	}
	if err := writeDay(t, instance, config, "2026-12-30", "u2", "Un seul"); err != nil {
		t.Fatal(err)
	}
	entries = daysOf(t, instance, config)
	if len(entries) != 1 || entries[0].Text != "Un seul" || entries[0].Covered != 1 {
		t.Fatalf("days = %+v, want the new summary to replace the day's one", entries)
	}
}

func TestADaySummaryRefusesABadDayABadTextAndAnUnknownMessage(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("c1", "thread-c", bankAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	refusals := map[string]struct {
		day, ids, text string
		want           error
	}{
		"day that does not exist": {day: "2026-02-30", ids: "u1", text: "x", want: ErrBadDay},
		"day written otherwise":   {day: "30/12/2026", ids: "u1", text: "x", want: ErrBadDay},
		"blank text":              {day: "2026-12-30", ids: "u1", text: "  \n ", want: ErrBadDaySummary},
		"text too large":          {day: "2026-12-30", ids: "u1", text: strings.Repeat("x", mailbox.MaxDaySummaryBytes+1), want: ErrBadDaySummary},
		"absent message":          {day: "2026-12-30", ids: "absent", text: "x", want: ErrNoMessage},
		"excluded message":        {day: "2026-12-30", ids: "c1", text: "x", want: ErrNoMessage},
		"no message":              {day: "2026-12-30", ids: "", text: "x", want: ErrNoIDs},
	}
	for name, refusal := range refusals {
		if err := writeDay(t, instance, config, refusal.day, refusal.ids, refusal.text); !errors.Is(err, refusal.want) {
			t.Fatalf("%s: error = %v, want %v", name, err, refusal.want)
		}
	}
	if entries := daysOf(t, instance, config); len(entries) != 0 {
		t.Fatalf("days = %+v, want none after the refusals", entries)
	}
}

func TestADaySummaryIsHiddenAtOnceAndErasedByThePassWhenItsMessageIsExcluded(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "", followClock(&now))
	fake.add(replyMail("c1", "thread-c", bankAddress, base.Add(time.Minute)))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	if err := writeDay(t, instance, config, "2026-12-30", "c1,u1", "Couvre la banque"); err != nil {
		t.Fatal(err)
	}
	if entries := daysOf(t, instance, config); len(entries) != 1 {
		t.Fatalf("days = %+v, want the summary before the exclusion", entries)
	}

	hidden := excludingTheBank(config)
	excluding := builtFrom(t, conn, hidden, fake)
	if entries := daysOf(t, excluding, hidden); len(entries) != 0 {
		t.Fatalf("days = %+v, want the summary hidden before any pass", entries)
	}
	if _, err := os.Stat(daysFileOf(config)); err != nil {
		t.Fatalf("days file stat = %v, want it still on disk until the pass", err)
	}
	syncOK(t, conn, hidden, fake)
	if _, err := os.Stat(daysFileOf(config)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("days file stat = %v, want it erased by the pass", err)
	}
}

func TestADaySummaryIsErasedWhenItsExcludedMessageHasAlreadyLeftTheStore(t *testing.T) {
	base := syncWhen()
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "", time.Now)
	fake.add(sentMail("s1", bankAddress, digestThread, base))
	syncOK(t, conn, config, fake)
	if err := writeDay(t, instance, config, "2026-12-30", "s1", "Couvre la banque"); err != nil {
		t.Fatal(err)
	}

	fake.remove("s1")
	syncOK(t, conn, config, fake)
	if _, err := os.Stat(daysFileOf(config)); err != nil {
		t.Fatalf("days file stat = %v, want the summary still on disk before the exclusion", err)
	}
	syncOK(t, conn, excludingTheBank(config), fake)
	if _, err := os.Stat(daysFileOf(config)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("days file stat = %v, want the summary erased", err)
	}
}

func TestTheDaysKeepSixtyDaysAndTheMostRecentFirst(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	first := base.AddDate(0, 0, 0).Format(time.DateOnly)
	last := base.AddDate(0, 0, mailbox.MaxDaySummaries).Format(time.DateOnly)
	for index := range mailbox.MaxDaySummaries + 1 {
		day := base.AddDate(0, 0, index).Format(time.DateOnly)
		if err := writeDay(t, instance, config, day, "u1", "jour "+day); err != nil {
			t.Fatal(err)
		}
	}
	entries := daysOf(t, instance, config)
	if len(entries) != mailbox.MaxDaySummaries {
		t.Fatalf("days = %d entries, want %d", len(entries), mailbox.MaxDaySummaries)
	}
	if entries[0].Day != last {
		t.Fatalf("first day = %s, want the most recent %s", entries[0].Day, last)
	}
	for _, entry := range entries {
		if entry.Day == first {
			t.Fatalf("day %s is still kept, want the oldest dropped once a new one arrived", first)
		}
	}
	if err := writeDay(t, instance, config, first, "u1", "trop ancien"); !errors.Is(err, ErrDayTooOld) {
		t.Fatalf("day older than the kept ones error = %v, want ErrDayTooOld", err)
	}
	if entries = daysOf(t, instance, config); len(entries) != mailbox.MaxDaySummaries || entries[0].Day != last {
		t.Fatalf("days after the refusal = %d entries, want them unchanged", len(entries))
	}
}

func TestAnUnreadableDaysFileIsKeptAndReportedWhileThePassGoesOn(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	syncOK(t, conn, config, fake)
	if err := os.WriteFile(daysFileOf(config), []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := instance.Run(context.Background(), operationDays, editCall(t, config, mailbox.FolderAll, nil)); !errors.Is(err, ErrDaysUnreadable) {
		t.Fatalf("days error = %v, want ErrDaysUnreadable", err)
	}
	if err := writeDay(t, instance, config, "2026-12-30", "u1", "nouveau"); !errors.Is(err, ErrDaysUnreadable) {
		t.Fatalf("day-write error = %v, want ErrDaysUnreadable", err)
	}
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	if err := syncWith(conn, config, fake); !errors.Is(err, ErrDaysUnreadable) {
		t.Fatalf("sync error = %v, want ErrDaysUnreadable reported", err)
	}
	if ids := untriagedIDs(t, instance, config); len(ids) != 2 {
		t.Fatalf("untriaged = %q, want the pass to store both messages", ids)
	}
	kept, err := os.ReadFile(daysFileOf(config))
	if err != nil || string(kept) != "{pas du json" {
		t.Fatalf("file after refused operations = %q, %v, want it kept as it was", kept, err)
	}
}

func TestADaySummaryStaysWhenItsMessagesLeaveTheStore(t *testing.T) {
	base := syncWhen()
	now := base
	fake := newFakeGmail()
	conn, config, instance := digestMailbox(t, fake, "bank.example", followClock(&now))
	fake.add(replyMail("u1", "thread-u1", friendAddress, base.Add(time.Minute)))
	fake.add(replyMail("u2", "thread-u2", friendAddress, base.Add(2*time.Minute)))
	syncOK(t, conn, config, fake)
	if err := writeDay(t, instance, config, "2026-12-30", "u1", "hier"); err != nil {
		t.Fatal(err)
	}
	fake.remove("u1")
	syncOK(t, conn, config, fake)
	if err := writeDay(t, instance, config, "2026-12-31", "u2", "aujourd'hui"); err != nil {
		t.Fatal(err)
	}
	entries := daysOf(t, instance, config)
	if len(entries) != 2 || entries[1].Text != "hier" {
		t.Fatalf("days = %+v, want the summary of the deleted message kept", entries)
	}
}
