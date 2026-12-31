package mail

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const imapRuleDate = "Mon, 04 Jan 2038 10:00:00 +0000"

func fakeRawDated(from, subject string) string {
	return fmt.Sprintf("From: %s\r\nTo: reader@example.test\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@example.test>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nbody\r\n", from, subject, imapRuleDate, subject)
}

func shopRule(t *testing.T, a *account, config connector.Config, actions string) {
	t.Helper()
	if _, err := ruleSet(t.Context(), a, ruleCall(config, map[string]string{paramRuleName: "shop", paramQuery: "Colis", "actions": actions})); err != nil {
		t.Fatalf("rule-set = %v, want nil", err)
	}
}

func imapRuleMailbox(t *testing.T, fake *fakeIMAP) (connector.Config, *account, *fakeIMAPFolder) {
	t.Helper()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	return config, a, inbox
}

func TestIMAPRuleStarsOnceAndDoesNotRunAgainAfterTheOperatorUnstars(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, inbox := imapRuleMailbox(t, fake)
	shopRule(t, a, config, "star")
	syncIMAP(t, a)
	uid := fake.uidsIn(inbox)[0]
	if !hasFlag(fake.flagsOf(inbox, uid), imap.FlagFlagged) {
		t.Fatal("the rule did not star the message")
	}
	fake.setFlags(inbox, uid)
	lib := syncIMAP(t, a)
	stores := len(fake.commandsContaining("UID STORE"))
	syncIMAP(t, a)
	if got := len(fake.commandsContaining("UID STORE")); got != stores {
		t.Fatalf("the rule wrote again: %d STORE commands, was %d", got, stores)
	}
	message, err := lib.Get(imapIdentity(inbox.name, inbox.validity, uid))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.RulesSeen, "shop") {
		t.Fatalf("RulesSeen after a flag refresh = %v, want shop", message.RulesSeen)
	}
}

func TestIMAPRuleArchiveMovesOnceAndKeepsTheMessageIdentity(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, inbox := imapRuleMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	before := fake.uidsIn(inbox)[0]
	identity := imapIdentity(inbox.name, inbox.validity, before)
	shopRule(t, a, config, "archive")
	syncIMAP(t, a)
	if len(fake.uidsIn(inbox)) != 0 || len(fake.uidsIn(archive)) != 1 {
		t.Fatal("the rule did not archive the message")
	}
	moves := len(fake.commandsContaining("UID MOVE"))
	lib := syncIMAP(t, a)
	if got := len(fake.commandsContaining("UID MOVE")); got != moves {
		t.Fatalf("the rule moved again: %d MOVE commands, was %d", got, moves)
	}
	message, err := lib.Get(identity)
	if err != nil {
		t.Fatalf("the archived message lost its identity: %v", err)
	}
	if slices.Contains(message.LabelIDs, mailbox.InboxLabel) {
		t.Fatal("the archived message is still in the inbox")
	}
}

func TestIMAPExcludedMessageIsNeverReadOrTouchedByARule(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@blocked.example", "Colis"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf, settingExclude: "blocked.example"})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	fake.setMoveSupport(true, true)
	syncIMAP(t, a)
	if got := fake.commandsContaining("UID STORE"); len(got) != 0 {
		t.Fatalf("a rule wrote on an excluded message: %v", got)
	}
	if got := fake.bodiesFetched(); len(got) != 0 {
		t.Fatalf("an excluded message had its body read: %v", got)
	}
	if ids := storedIDs(t, config); len(ids) != 0 {
		t.Fatalf("an excluded message is stored: %v", ids)
	}
}

func TestIMAPSnoozeArchivesAndReleasesBackToTheInboxUnread(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	fake.setFlags(inbox, fake.uidsIn(inbox)[0], imap.FlagSeen)

	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	if _, err := snooze(t.Context(), a, call); err != nil {
		t.Fatalf("snooze = %v, want nil", err)
	}
	if len(fake.uidsIn(inbox)) != 0 || len(fake.uidsIn(archive)) != 1 {
		t.Fatal("the snoozed message did not leave the inbox for the archive")
	}
	lib := syncIMAP(t, a)
	kept, err := lib.Get(message.ID)
	if err != nil {
		t.Fatalf("the snoozed message lost its identity: %v", err)
	}
	if slices.Contains(kept.LabelIDs, mailbox.InboxLabel) {
		t.Fatal("the snoozed message is still in the inbox")
	}
	if dates := snoozesOf(t, lib); !dates.Holds(message.ID) {
		t.Fatal("the snooze date was lost")
	}

	setDate(t, config, message.ID, time.Now().Add(-time.Minute).UTC())
	lib = syncIMAP(t, a)
	if len(fake.uidsIn(inbox)) != 1 || len(fake.uidsIn(archive)) != 0 {
		t.Fatal("the due message did not return to the inbox")
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); hasFlag(got, imap.FlagSeen) {
		t.Fatalf("the returned message is read: flags %v", got)
	}
	back, err := lib.Get(message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(back.LabelIDs, mailbox.InboxLabel) || !slices.Contains(back.LabelIDs, mailbox.UnreadLabel) {
		t.Fatalf("labels after the release = %v, want inbox and unread", back.LabelIDs)
	}
	if dates := snoozesOf(t, lib); dates.Holds(message.ID) {
		t.Fatal("the released message kept its snooze date")
	}
}

func TestIMAPSnoozeWithoutCopyUIDKeepsTheMoveAndSaysSo(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	fake.setCopyUIDOmitted(true)

	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	_, err := snooze(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPSnoozeUntracked) {
		t.Fatalf("snooze = %v, want ErrIMAPSnoozeUntracked", err)
	}
	if errors.Is(err, connector.ErrUnsent) {
		t.Fatal("a snooze that moved the message is reported as unsent")
	}
	if len(fake.uidsIn(inbox)) != 0 || len(fake.uidsIn(archive)) != 1 {
		t.Fatal("the message did not leave the inbox")
	}
}

func TestIMAPKeywordIsALabelThatWritesAndRemovesTheServerFlag(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"), "work")
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	lib := syncIMAP(t, a)
	labels, err := lib.Labels()
	if err != nil {
		t.Fatal(err)
	}
	if _, found := labelIDOf(labels, "work"); !found {
		t.Fatalf("labels = %v, want the keyword work", labels)
	}
	other := bySubject(t, lib)["Facture"]
	add := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: other.ID, paramLabel: "work", paramAction: actionAdd})
	if _, err := labelEditOp(t.Context(), a, add); err != nil {
		t.Fatalf("label add = %v, want nil", err)
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[1]); !hasFlag(got, "Work") {
		t.Fatalf("server flags after the label add = %v, want Work", got)
	}
	remove := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: other.ID, paramLabel: "work", paramAction: actionRemove})
	if _, err := labelEditOp(t.Context(), a, remove); err != nil {
		t.Fatalf("label remove = %v, want nil", err)
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[1]); hasFlag(got, "Work") {
		t.Fatalf("server flags after the label remove = %v, want no Work", got)
	}
}

func TestIMAPKeywordRefusedWhenThePermanentFlagsDoNotKeepIt(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"), "work")
	fake.setPermanent(inbox, `\Seen \Flagged \Deleted`)
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	lib := syncIMAP(t, a)
	message := bySubject(t, lib)["Colis"]
	stores := len(fake.commandsContaining("UID STORE"))
	add := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramLabel: "work", paramAction: actionRemove})
	_, err := labelEditOp(t.Context(), a, add)
	if !errors.Is(err, ErrIMAPFlagNotKept) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("label change = %v, want ErrIMAPFlagNotKept wrapped in connector.ErrUnsent", err)
	}
	if got := len(fake.commandsContaining("UID STORE")); got != stores {
		t.Fatalf("a refused keyword change sent %d STORE commands", got-stores)
	}
}

func TestIMAPPlanRefusesWhatTheServerCannotHoldAsAKeyword(t *testing.T) {
	cases := []struct {
		name   string
		label  string
		wanted error
	}{
		{name: "a keyword with a space", label: keywordLabelPrefixed("a b"), wanted: ErrIMAPKeyword},
		{name: "a keyword with a paren", label: keywordLabelPrefixed("a(b"), wanted: ErrIMAPKeyword},
		{name: "a dollar keyword", label: keywordLabelPrefixed("$Forwarded"), wanted: ErrIMAPKeyword},
		{name: "a folder label", label: imapFolderLabelPrefix + "Projets", wanted: ErrIMAPNoLabel},
		{name: "a system label", label: mailbox.SentLabel, wanted: ErrIMAPNoLabel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planIMAP(mailbox.Change{Add: []string{tc.label}})
			if !errors.Is(err, tc.wanted) {
				t.Fatalf("planIMAP(%q) = %v, want %v", tc.label, err, tc.wanted)
			}
		})
	}
	if _, err := planIMAP(mailbox.Change{Add: []string{keywordLabelPrefixed("Work")}}); err != nil {
		t.Fatalf("planIMAP of a plain keyword = %v, want nil", err)
	}
}

func keywordLabelPrefixed(name string) string {
	return imapKeywordLabelPrefix + name
}

func TestIMAPFlagsRefreshedOnceAMessageIsStoredKeepTheirRulesSeen(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, inbox := imapRuleMailbox(t, fake)
	shopRule(t, a, config, "star")
	lib := syncIMAP(t, a)
	identity := imapIdentity(inbox.name, inbox.validity, fake.uidsIn(inbox)[0])
	message, err := lib.Get(identity)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.RulesSeen, "shop") {
		t.Fatalf("RulesSeen = %v, want shop", message.RulesSeen)
	}
	fake.setFlags(inbox, fake.uidsIn(inbox)[0], imap.FlagSeen)
	lib = syncIMAP(t, a)
	message, err = lib.Get(identity)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(message.RulesSeen, "shop") {
		t.Fatalf("RulesSeen after a flag refresh = %v, want shop", message.RulesSeen)
	}
}

func TestIMAPRuleLeavesAProvisionalCopyAlone(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, inbox := imapRuleMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	shopRule(t, a, config, "star")
	syncIMAP(t, a)
	origin := imapIdentity(inbox.name, inbox.validity, fake.uidsIn(inbox)[0])
	fake.setFlags(inbox, fake.uidsIn(inbox)[0])
	syncIMAP(t, a)
	stores := len(fake.commandsContaining("UID STORE"))

	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	moved := false
	fake.setExamineHook(func(name string) {
		if name != "Archive" || moved {
			return
		}
		moved = true
		raw := fakeRawDated("alice@example.test", "Colis")
		fake.remove(inbox, fake.uidsIn(inbox)[0])
		uid := fake.add(archive, raw)
		if err := lib.appendIMAPMove(imapMove{Identity: origin, Folder: archive.name, Validity: archive.validity, UID: uid}); err != nil {
			t.Error(err)
		}
	})
	syncIMAP(t, a)
	fake.setExamineHook(nil)
	if got := len(fake.commandsContaining("UID STORE")); got != stores {
		t.Fatalf("the rule wrote %d STORE commands on the provisional copy, want none", got-stores)
	}
	lib = syncIMAP(t, a)
	if _, err := lib.Get(origin); err != nil {
		t.Fatalf("the origin identity is lost after the journal: %v", err)
	}
	if got := len(fake.commandsContaining("UID STORE")); got != stores {
		t.Fatalf("STORE commands after the journal pass = %d, want none", got-stores)
	}
}

func TestIMAPPassOpensAWriterOnlyWhenThereIsSomethingToWrite(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, _ := imapRuleMailbox(t, fake)
	before := fake.connected()
	syncIMAP(t, a)
	if got := fake.connected() - before; got != 1 {
		t.Fatalf("a pass with nothing to write opened %d connections, want 1", got)
	}
	shopRule(t, a, config, "star")
	before = fake.connected()
	syncIMAP(t, a)
	if got := fake.connected() - before; got != 2 {
		t.Fatalf("a pass with a rule to apply opened %d connections, want 2", got)
	}
}

func TestIMAPRuleLabelWritesTheKeywordFlag(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"), "work")
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "label:work")
	syncIMAP(t, a)
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); !hasFlag(got, "work") {
		t.Fatalf("server flags after the rule = %v, want work", got)
	}
}

func TestIMAPUndoKeepsIdentityRulesSeenAndKeywords(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"), "work")
	archive := fake.addFolder("Archive", imapFolderArchive)
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	syncIMAP(t, a)
	identity := imapIdentity(inbox.name, inbox.validity, fake.uidsIn(inbox)[0])

	out := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: identity, paramTo: mailbox.FolderArchive})
	if _, err := move(t.Context(), a, out); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, a)
	back := editCall(t, config, mailbox.FolderArchive, map[string]string{paramIDs: identity, paramTo: mailbox.FolderInbox})
	if _, err := move(t.Context(), a, back); err != nil {
		t.Fatalf("back to the inbox = %v, want nil", err)
	}
	lib := syncIMAP(t, a)
	if len(fake.uidsIn(archive)) != 0 || len(fake.uidsIn(inbox)) != 1 {
		t.Fatal("the message is not back in the inbox")
	}
	message, err := lib.Get(identity)
	if err != nil {
		t.Fatalf("the undone message lost its identity: %v", err)
	}
	if !slices.Contains(message.RulesSeen, "shop") {
		t.Fatalf("RulesSeen after the undo = %v, want shop", message.RulesSeen)
	}
	if !slices.Contains(message.LabelIDs, imapKeywordLabelPrefix+"work") || !slices.Contains(message.LabelIDs, mailbox.InboxLabel) {
		t.Fatalf("labels after the undo = %v, want the keyword and the inbox", message.LabelIDs)
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); !hasFlag(got, "work") || !hasFlag(got, imap.FlagFlagged) {
		t.Fatalf("server flags after the undo = %v, want work and flagged", got)
	}
}

func TestIMAPReminderOfAMessageExcludedSinceComesBackAtItsDate(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	if _, err := snooze(t.Context(), a, call); err != nil {
		t.Fatalf("snooze = %v, want nil", err)
	}
	syncIMAP(t, a)
	config.Settings.Settings[settingExclude] = "example.test"
	a = imapAccount(t, config, fakeIMAPPassword)
	for range 3 {
		syncIMAP(t, a)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if lib.Has(message.ID) {
		t.Fatal("the excluded message is still stored")
	}
	if !snoozesOf(t, lib).Holds(message.ID) || len(fake.uidsIn(archive)) != 1 {
		t.Fatal("the reminder left before its date")
	}
	fake.addFolder("Zone", `\HasNoChildren`)
	syncIMAP(t, a)
	fake.dropFolder("Zone")
	syncIMAP(t, a)
	if state, err := lib.imapState(); err != nil || state.Folders["Zone"] != nil {
		t.Fatalf("a folder gone from the server is still known: %v", err)
	}
	setDate(t, config, message.ID, time.Now().Add(-time.Minute).UTC())
	syncIMAP(t, a)
	if len(fake.uidsIn(inbox)) != 1 || len(fake.uidsIn(archive)) != 0 {
		t.Fatalf("inbox %d, archive %d; want the message back in the inbox", len(fake.uidsIn(inbox)), len(fake.uidsIn(archive)))
	}
	if snoozesOf(t, lib).Holds(message.ID) {
		t.Fatal("the reminder is still held after the release")
	}
	syncIMAP(t, a)
	if lib.Has(message.ID) || len(lib.List()) != 0 {
		t.Fatal("the released message is stored although its domain is excluded")
	}
}

func TestIMAPReminderSurvivesAnExclusionAddedThenLifted(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, _ := imapWriteMailbox(t, fake)
	fake.addFolder("Archive", imapFolderArchive)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	if _, err := snooze(t.Context(), a, call); err != nil {
		t.Fatalf("snooze = %v, want nil", err)
	}
	syncIMAP(t, a)
	for _, exclude := range []string{"example.test", ""} {
		config.Settings.Settings[settingExclude] = exclude
		a = imapAccount(t, config, fakeIMAPPassword)
		syncIMAP(t, a)
		syncIMAP(t, a)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if !lib.Has(message.ID) || !snoozesOf(t, lib).Holds(message.ID) {
		t.Fatal("the message lost its identity or its reminder")
	}
}

func TestIMAPReminderLostOutsideTheBoxIsReportedOnce(t *testing.T) {
	for name, attrs := range map[string]string{"another folder": `\HasNoChildren`, "the trash": `\Trash`, "the spam": `\Junk`} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIMAP(t, true, false)
			fake.setMoveSupport(true, true)
			config, a, message, _ := imapWriteMailbox(t, fake)
			archive := fake.addFolder("Archive", imapFolderArchive)
			other := fake.addFolder("Other", attrs)
			until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
			if _, err := snooze(t.Context(), a, call); err != nil {
				t.Fatalf("snooze = %v, want nil", err)
			}
			wantLostReminders(t, syncIMAP(t, a))
			fake.remove(archive, fake.uidsIn(archive)[0])
			fake.add(other, fakeRawDated("alice@example.test", "Colis"))
			syncIMAP(t, a)
			lib := syncIMAP(t, a)
			if snoozesOf(t, lib).Holds(message.ID) {
				t.Fatal("the reminder is still held for a message that left")
			}
			wantLostReminders(t, lib, until)
		})
	}
}

func wantLostReminders(t *testing.T, lib *library, dates ...string) {
	t.Helper()
	state, err := lib.Notices()
	if err != nil {
		t.Fatal(err)
	}
	var lost []string
	for _, notice := range state.Pending {
		if notice.Key == keyNoticeReminder {
			lost = append(lost, fmt.Sprint(notice.Params[paramNoticeUntil]))
		}
	}
	if !slices.Equal(lost, dates) {
		t.Fatalf("lost reminders reported = %v, want %v", lost, dates)
	}
}

func TestIMAPMessageBehindTheEvictionHorizonIsNotRuled(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.RaiseHorizon(time.Date(2039, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	syncIMAP(t, a)
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); hasFlag(got, imap.FlagFlagged) {
		t.Fatalf("a message behind the horizon was ruled: flags %v", got)
	}
}

func TestIMAPPassWritesEveryEditThroughOneConnection(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.addFolder("Archive", imapFolderArchive)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	if _, err := ruleSet(t.Context(), a, ruleCall(config, map[string]string{paramRuleName: "bill", paramQuery: "Facture", "actions": "archive"})); err != nil {
		t.Fatalf("rule-set = %v, want nil", err)
	}
	before := fake.connected()
	syncIMAP(t, a)
	if got := fake.connected() - before; got != 2 {
		t.Fatalf("a pass with two edits opened %d connections, want one to read and one to write", got)
	}
	if len(fake.uidsIn(inbox)) != 1 {
		t.Fatal("the archive rule did not move its message")
	}
}

func snoozesOf(t *testing.T, lib *library) mailbox.Snoozes {
	t.Helper()
	dates, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	return dates
}

func loginRefusedFromTheReadConnection(fake *fakeIMAP) {
	fake.setExamineHook(func(name string) {
		if name == "INBOX" {
			fake.setRefuseLogin(true)
		}
	})
}

func loginRefusedAfterTheReads(fake *fakeIMAP, last string) {
	fake.setExamineHook(func(name string) {
		if name == last {
			fake.setRefuseLogin(true)
		}
	})
}

func clearOutage(fake *fakeIMAP) {
	fake.setExamineHook(nil)
	fake.setRefuseLogin(false)
}

func TestIMAPCancelledReadStartsNoWriteConnectionNorRule(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("Archive", imapFolderArchive)
	config, a, inbox := imapRuleMailbox(t, fake)
	shopRule(t, a, config, "star")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake.setExamineHook(func(name string) {
		if name == "INBOX" {
			cancel()
		}
	})
	before := fake.connected()
	err := a.sync(ctx)
	clearOutage(fake)
	if err == nil {
		t.Fatal("a pass cancelled while reading reported no error")
	}
	if got := fake.connected() - before; got != 1 {
		t.Fatalf("a pass cancelled while reading opened %d connections, want the read one only", got)
	}
	if got := fake.commandsContaining("UID STORE"); len(got) != 0 {
		t.Fatalf("a pass cancelled while reading wrote: %v", got)
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); hasFlag(got, imap.FlagFlagged) {
		t.Fatal("the rule ran after the cancelled read")
	}
}

func TestIMAPLoginRefusedOnTheWriteConnectionStopsTheRulesOnce(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, _ := imapRuleMailbox(t, fake)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	if _, err := ruleSet(t.Context(), a, ruleCall(config, map[string]string{paramRuleName: "bill", paramQuery: "Colis", "actions": "unread"})); err != nil {
		t.Fatalf("rule-set = %v, want nil", err)
	}
	loginRefusedFromTheReadConnection(fake)
	logins := fake.sent("LOGIN")
	err := a.sync(t.Context())
	clearOutage(fake)
	if !errors.Is(err, ErrIMAPLogin) {
		t.Fatalf("sync = %v, want ErrIMAPLogin", err)
	}
	if got := strings.Count(err.Error(), ErrIMAPLogin.Error()); got != 1 {
		t.Fatalf("the login refusal was reported %d times, want once", got)
	}
	if got := fake.sent("LOGIN") - logins; got != 2 {
		t.Fatalf("LOGIN commands = %d, want the read connection and one write attempt", got)
	}
}

func TestIMAPLoginRefusedOnTheWriteConnectionStopsTheReleasesOnce(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	lib := syncIMAP(t, a)
	for _, message := range lib.List() {
		setDate(t, config, message.ID, time.Now().Add(-time.Minute).UTC())
	}
	loginRefusedFromTheReadConnection(fake)
	err := a.sync(t.Context())
	clearOutage(fake)
	if !errors.Is(err, ErrIMAPLogin) {
		t.Fatalf("sync = %v, want ErrIMAPLogin", err)
	}
	if got := strings.Count(err.Error(), ErrIMAPLogin.Error()); got != 1 {
		t.Fatalf("the login refusal was reported %d times, want once", got)
	}
}

func TestIMAPLoginRefusedStopsTheReleasesAfterTheRules(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	fake.addFolder("Zz", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if _, err := snooze(t.Context(), a, editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})); err != nil {
		t.Fatalf("snooze = %v, want nil", err)
	}
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	setDate(t, config, message.ID, time.Now().Add(-time.Minute).UTC())
	loginRefusedAfterTheReads(fake, "Zz")
	logins := fake.sent("LOGIN")
	err := a.sync(t.Context())
	clearOutage(fake)
	if got := fake.sent("LOGIN") - logins; got != 2 {
		t.Fatalf("LOGIN commands = %d, want the read connection and one write attempt", got)
	}
	if got := strings.Count(err.Error(), ErrIMAPLogin.Error()); got != 1 {
		t.Fatalf("the login refusal was reported %d times, want once: the releases ran after the rules", got)
	}
	if got := fake.uidsIn(archive); len(got) != 1 {
		t.Fatalf("the due message left the archive after the rules stopped: %v", got)
	}
}

func TestIMAPFolderFailureDoesNotStopTheRules(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.addFolder("Work", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	shopRule(t, a, config, "star")
	fake.setExamineHook(func(name string) {
		if name == "Work" {
			fake.dropFolder("Work")
		}
	})
	err := a.sync(t.Context())
	clearOutage(fake)
	if err == nil {
		t.Fatal("a folder that vanished during the pass was not reported")
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); !hasFlag(got, imap.FlagFlagged) {
		t.Fatal("the rule did not run although only one folder failed")
	}
}

func TestIMAPSnoozeOfTwoMessagesKeepsTheDateOfTheMovedOne(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	archive := fake.addFolder("Archive", imapFolderArchive)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	lib := syncIMAP(t, a)
	lost := bySubject(t, lib)["Colis"]
	kept := bySubject(t, lib)["Facture"]
	fake.setCopyUIDOmittedFor(fake.uidsIn(inbox)[0])

	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: lost.ID + "," + kept.ID, paramUntil: until})
	_, err := snooze(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPSnoozeUntracked) {
		t.Fatalf("snooze = %v, want ErrIMAPSnoozeUntracked", err)
	}
	if len(fake.uidsIn(archive)) != 2 {
		t.Fatalf("archived messages = %d, want both moved", len(fake.uidsIn(archive)))
	}
	dates := snoozesOf(t, lib)
	if dates.Holds(lost.ID) {
		t.Fatal("the message whose new place is unknown kept its return date")
	}
	if !dates.Holds(kept.ID) {
		t.Fatal("the message that was moved with its place lost its return date")
	}
}

func TestIMAPRuleSetRefusesAFolderLabelBeforeAnyLocalWrite(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.addFolder("Projets", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	syncIMAP(t, a)
	_, err := ruleSet(t.Context(), a, ruleCall(config, map[string]string{paramRuleName: "dossier", paramQuery: "Colis", "actions": "label:Projets"}))
	if !errors.Is(err, ErrIMAPNoLabel) {
		t.Fatalf("rule-set = %v, want ErrIMAPNoLabel", err)
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	rules, err := lib.Rules()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Fatalf("the refused rule was stored: %v", rules)
	}
}

func TestIMAPReadOutageOpensNoWriteConnectionAndRunsNoRule(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawDated("alice@example.test", "Colis"))
	fake.add(inbox, fakeRawDated("bob@example.test", "Facture"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	lib := syncIMAP(t, a)
	shopRule(t, a, config, "star")
	setDate(t, config, bySubject(t, lib)["Facture"].ID, time.Now().Add(-time.Minute).UTC())
	imapSettingsOf(t, a).timeouts = imap.Timeouts{Handshake: time.Minute, Command: imapShortTimeout}
	fake.setSilentOn("EXAMINE")
	logins := fake.sent("LOGIN")
	err := withWatchdog(t, fake, func() error { return a.sync(t.Context()) })
	fake.setSilentOn("")
	if !errors.Is(err, ErrIMAPNetwork) {
		t.Fatalf("pass = %v, want ErrIMAPNetwork", err)
	}
	if got := strings.Count(err.Error(), ErrIMAPNetwork.Error()); got != 1 {
		t.Fatalf("the network outage was reported %d times, want once", got)
	}
	if got := fake.sent("LOGIN") - logins; got != 1 {
		t.Fatalf("LOGIN commands = %d, want the read connection only", got)
	}
	if got := fake.commandsContaining("UID STORE"); len(got) != 0 {
		t.Fatalf("a rule or a release wrote after the read outage: %v", got)
	}
}
