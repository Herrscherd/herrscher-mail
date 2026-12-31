package mail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

const imapFolderArchive = `\Archive`

func hasFlag(flags []string, wanted string) bool {
	return slices.ContainsFunc(flags, func(flag string) bool { return strings.EqualFold(flag, wanted) })
}

func imapWriteMailbox(t *testing.T, fake *fakeIMAP) (connector.Config, *account, mailbox.Message, *fakeIMAPFolder) {
	t.Helper()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Target", "body"))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	a := imapAccount(t, config, fakeIMAPPassword)
	message := bySubject(t, syncIMAP(t, a))["Target"]
	return config, a, message, inbox
}

func TestIMAPReadAndStarWriteTheServerFlags(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	uid := fake.uidsIn(inbox)[0]

	read := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	if _, err := mark(t.Context(), a, read); err != nil {
		t.Fatalf("mark read = %v, want nil", err)
	}
	if got := fake.flagsOf(inbox, uid); !hasFlag(got, imap.FlagSeen) {
		t.Fatalf("server flags after read = %v, want \\Seen", got)
	}

	star := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceStarred})
	if _, err := mark(t.Context(), a, star); err != nil {
		t.Fatalf("mark starred = %v, want nil", err)
	}
	if got := fake.flagsOf(inbox, uid); !hasFlag(got, imap.FlagFlagged) {
		t.Fatalf("server flags after star = %v, want \\Flagged", got)
	}
}

func TestIMAPArchiveMovesTheMessageWithMove(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderArchive})
	if _, err := move(t.Context(), a, call); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	if got := fake.uidsIn(inbox); len(got) != 0 {
		t.Fatalf("INBOX still holds UIDs %v after the archive", got)
	}
	if got := fake.uidsIn(archive); len(got) != 1 {
		t.Fatalf("Archive holds %d messages, want the moved one", len(got))
	}
	if fake.sent("UID MOVE") != 1 {
		t.Fatalf("UID MOVE sent %d times, want once", fake.sent("UID MOVE"))
	}
}

func TestIMAPArchiveCopiesDeletesAndExpungesWithoutMove(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(false, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderArchive})
	if _, err := move(t.Context(), a, call); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	if got := fake.uidsIn(inbox); len(got) != 0 {
		t.Fatalf("INBOX still holds UIDs %v after the archive", got)
	}
	if got := fake.uidsIn(archive); len(got) != 1 {
		t.Fatalf("Archive holds %d messages, want the copied one", len(got))
	}
	if fake.sent("UID COPY") != 1 || fake.sent("UID EXPUNGE") != 1 {
		t.Fatalf("COPY sent %d, EXPUNGE sent %d, want one each", fake.sent("UID COPY"), fake.sent("UID EXPUNGE"))
	}
}

func TestIMAPMoveWithoutMoveOrUIDPLUSIsRefusedBeforeAnyChange(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(false, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.addFolder("Archive", imapFolderArchive)
	uid := fake.uidsIn(inbox)[0]
	before := fake.sent("UID STORE")

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderArchive})
	_, err := move(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPNoMove) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("archive = %v, want ErrIMAPNoMove wrapped in connector.ErrUnsent", err)
	}
	if fake.sent("UID STORE") != before || len(fake.flagsOf(inbox, uid)) != 0 {
		t.Fatal("a refused move still changed the server")
	}
}

func TestIMAPMissingSpecialFolderIsNamedAndRefused(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	uid := fake.uidsIn(inbox)[0]

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderTrash})
	_, err := move(t.Context(), a, call)
	var missing *imapMissingFolderError
	if !errors.As(err, &missing) || missing.attr != imapAttrTrash {
		t.Fatalf("trash without a \\Trash folder = %v, want a missing-folder error naming %s", err, imapAttrTrash)
	}
	if fake.sent("UID MOVE") != 0 || fake.uidsIn(inbox)[0] != uid {
		t.Fatal("a refused trash still changed the server")
	}
}

func TestIMAPReadOnlyFolderIsRefusedBeforeAnyChange(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.setReadOnly(inbox, true)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPFolderReadOnly) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("mark read on a read-only folder = %v, want ErrIMAPFolderReadOnly", err)
	}
	if fake.sent("UID STORE") != 0 {
		t.Fatal("a read-only folder still received a STORE")
	}
}

func TestIMAPUIDValidityChangeWritesNothing(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.setValidity(inbox, 99)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPValidity) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("mark after a UIDVALIDITY change = %v, want ErrIMAPValidity", err)
	}
	if fake.sent("UID STORE") != 0 {
		t.Fatal("a changed folder still received a STORE")
	}
}

func TestIMAPFlagTheFolderDoesNotKeepIsRefusedBeforeAnyChange(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.setPermanent(inbox, `\Flagged`)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPFlagNotKept) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("mark read on a folder without \\Seen = %v, want ErrIMAPFlagNotKept", err)
	}
	if fake.sent("UID STORE") != 0 {
		t.Fatal("a folder that does not keep the flag still received a STORE")
	}
}

func TestIMAPServerRefusalIsNotAppliedAndKeepsTheLocalLabel(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.setRefuseWrites(true)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	var unknown *unknownOutcomeError
	if !errors.Is(err, connector.ErrUnsent) || errors.As(err, &unknown) {
		t.Fatalf("refused STORE = %v, want a not-applied error", err)
	}
	if !slices.Contains(bySubject(t, syncIMAP(t, a))["Target"].LabelIDs, mailbox.UnreadLabel) {
		t.Fatal("a refused read removed the local UNREAD label")
	}
	if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); hasFlag(got, imap.FlagSeen) {
		t.Fatalf("the refused read changed the server flags to %v", got)
	}
}

func TestIMAPRefusedExpungeAfterTheCopyIsAnUnknownOutcome(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(false, true)
	config, a, message, _ := imapWriteMailbox(t, fake)
	archive := fake.addFolder("Archive", imapFolderArchive)
	fake.setRefuseVerb("EXPUNGE")

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderArchive})
	_, err := move(t.Context(), a, call)
	var unknown *unknownOutcomeError
	if !errors.As(err, &unknown) {
		t.Fatalf("refused EXPUNGE after the COPY = %v, want an unknown outcome", err)
	}
	if errors.Is(err, connector.ErrUnsent) {
		t.Fatal("a refusal after the COPY was reported as not applied")
	}
	if got := fake.uidsIn(archive); len(got) != 1 {
		t.Fatalf("Archive holds %d messages, want the copy the server kept", len(got))
	}
}

func TestIMAPCutAfterTheCommandIsSentIsAnUnknownOutcome(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, _ := imapWriteMailbox(t, fake)
	fake.setDropAfterSend(true)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	var unknown *unknownOutcomeError
	if !errors.As(err, &unknown) {
		t.Fatalf("cut after the STORE = %v, want an unknown outcome", err)
	}
	if errors.Is(err, connector.ErrUnsent) {
		t.Fatal("a cut connection was reported as not applied")
	}
}

func TestIMAPSnoozeNeedsUIDPlusAndChangesNothingWithoutIt(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, false)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.addFolder("Archive", imapFolderArchive)
	before := fake.uidsIn(inbox)

	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	_, err := snooze(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPNoSnooze) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("snooze = %v, want ErrIMAPNoSnooze", err)
	}
	if !slices.Equal(fake.uidsIn(inbox), before) {
		t.Fatal("a refused snooze moved the message")
	}
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	dates, err := lib.Snoozes()
	if err != nil {
		t.Fatal(err)
	}
	if dates.Holds(message.ID) {
		t.Fatal("a refused snooze kept a return date")
	}
}

func TestIMAPMoveLeavesAMessageAlreadyWhereItIsAsked(t *testing.T) {
	cases := []struct{ name, folder, attrs, destination string }{
		{name: "archive from the archive", folder: "Archive", attrs: imapFolderArchive, destination: mailbox.FolderArchive},
		{name: "archive from a user folder", folder: "Projets", attrs: `\HasNoChildren`, destination: mailbox.FolderArchive},
		{name: "trash from the trash", folder: "Trash", attrs: `\Trash`, destination: mailbox.FolderTrash},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeIMAP(t, true, false)
			fake.setMoveSupport(true, true)
			fake.addFolder("INBOX", `\HasNoChildren`)
			folder := fake.addFolder(tc.folder, tc.attrs)
			fake.add(folder, fakeRawFrom("alice@example.test", "Target", "body"))
			config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
			a := imapAccount(t, config, fakeIMAPPassword)
			message := bySubject(t, syncIMAP(t, a))["Target"]

			call := editCall(t, config, mailbox.FolderAll, map[string]string{paramIDs: message.ID, paramTo: tc.destination})
			if _, err := move(t.Context(), a, call); err != nil {
				t.Fatalf("move = %v, want nil", err)
			}
			if fake.sent("UID MOVE") != 0 {
				t.Fatal("a message already in place was moved")
			}
			if got := fake.uidsIn(folder); len(got) != 1 || got[0] != 1 {
				t.Fatalf("%s holds %v, want the untouched message", tc.folder, got)
			}
		})
	}
}

func TestIMAPFailureBeforeAnyWriteIsReportedAsNotSent(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, _ := imapWriteMailbox(t, fake)
	fake.dropFolder("INBOX")

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: choiceRead})
	_, err := mark(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPRefused) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("mark in a folder the server lost = %v, want ErrIMAPRefused wrapped in connector.ErrUnsent", err)
	}
}

func TestIMAPReplyToAllNeverCopiesTheMailboxOrItsAliases(t *testing.T) {
	const alias = "team@example.test"
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	raw := fakeRawFrom("alice@example.test", "Target", "body")
	fake.add(inbox, strings.Replace(raw, "To: reader@example.test", "To: reader@example.test, "+alias+", carol@example.test", 1))
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf, settingAliases: alias})
	a := imapAccount(t, config, fakeIMAPPassword)
	message := bySubject(t, syncIMAP(t, a))["Target"]

	draft, err := a.drafting().writeDraft(context.Background(), draftEdit{reply: given{value: message.ID, ok: true}, all: given{value: allRecipientsValue, ok: true}})
	if err != nil {
		t.Fatal(err)
	}
	if recipients := draft.To + draft.Cc; strings.Contains(recipients, alias) || strings.Contains(recipients, fakeIMAPUser) {
		t.Errorf("to = %q, cc = %q, want neither the mailbox nor its alias", draft.To, draft.Cc)
	}
	if !strings.Contains(draft.To, "alice@example.test") || !strings.Contains(draft.Cc, "carol@example.test") {
		t.Errorf("to = %q, cc = %q, want Alice then Carol", draft.To, draft.Cc)
	}
}

func TestIMAPUserLabelIsRefusedByThePlanner(t *testing.T) {
	if _, err := planIMAP(mailbox.Change{Add: []string{"Label_42"}}); !errors.Is(err, ErrIMAPNoLabel) {
		t.Fatalf("planIMAP of a user label = %v, want ErrIMAPNoLabel", err)
	}
}

func TestIMAPNothingIsWrittenWhenOneFolderOfTheChangeIsRefused(t *testing.T) {
	cases := map[string]struct {
		spoil func(fake *fakeIMAP, folder *fakeIMAPFolder)
		want  error
	}{
		"read only":           {spoil: func(fake *fakeIMAP, folder *fakeIMAPFolder) { fake.setReadOnly(folder, true) }, want: ErrIMAPFolderReadOnly},
		"new UIDVALIDITY":     {spoil: func(fake *fakeIMAP, folder *fakeIMAPFolder) { fake.setValidity(folder, 99) }, want: ErrIMAPValidity},
		"flag not kept":       {spoil: func(fake *fakeIMAP, folder *fakeIMAPFolder) { fake.setPermanent(folder, `\Flagged`) }, want: ErrIMAPFlagNotKept},
		"folder that is gone": {spoil: func(fake *fakeIMAP, folder *fakeIMAPFolder) { fake.dropFolder(folder.name) }, want: ErrIMAPRefused},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIMAP(t, true, false)
			inbox := fake.addFolder("INBOX", `\HasNoChildren`)
			other := fake.addFolder("Projets", `\HasNoChildren`)
			fake.add(inbox, fakeRawFrom("alice@example.test", "First", "body"))
			fake.add(other, fakeRawFrom("alice@example.test", "Second", "body"))
			config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
			a := imapAccount(t, config, fakeIMAPPassword)
			messages := bySubject(t, syncIMAP(t, a))
			tc.spoil(fake, other)

			ids := messages["First"].ID + "," + messages["Second"].ID
			call := editCall(t, config, mailbox.FolderAll, map[string]string{paramIDs: ids, paramTo: choiceRead})
			_, err := mark(t.Context(), a, call)
			if !errors.Is(err, tc.want) || !errors.Is(err, connector.ErrUnsent) {
				t.Fatalf("mark = %v, want %v wrapped in connector.ErrUnsent", err, tc.want)
			}
			if got := fake.flagsOf(inbox, fake.uidsIn(inbox)[0]); fake.sent("UID STORE") != 0 || len(got) != 0 {
				t.Fatalf("the accepted folder was written before the refusal: flags = %v", got)
			}
		})
	}
}

func TestIMAPTargetFolderWithALineBreakReceivesNoCommand(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setMoveSupport(true, true)
	config, a, message, inbox := imapWriteMailbox(t, fake)
	fake.addFolder("Bad\r\nName", `\Trash`)

	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramTo: mailbox.FolderTrash})
	_, err := move(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPFolderName) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("trash = %v, want ErrIMAPFolderName wrapped in connector.ErrUnsent", err)
	}
	if got := fake.uidsIn(inbox); len(got) != 1 || fake.sent("UID MOVE") != 0 {
		t.Fatalf("INBOX holds %v and MOVE was sent %d times, want the message in place and no command", got, fake.sent("UID MOVE"))
	}
}
