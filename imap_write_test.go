package mail

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const imapFolderArchive = `\Archive`

func hasFlag(flags []string, wanted string) bool {
	return slices.ContainsFunc(flags, func(flag string) bool { return strings.EqualFold(flag, wanted) })
}

func imapWriteMailbox(t *testing.T, fake *fakeIMAP) (contracts.ConnectorConfig, *account, mailbox.Message, *fakeIMAPFolder) {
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
	if !errors.Is(err, ErrIMAPNoMove) || !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("archive = %v, want ErrIMAPNoMove wrapped in ErrConnectorUnsent", err)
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
	if !errors.Is(err, ErrIMAPFolderReadOnly) || !errors.Is(err, contracts.ErrConnectorUnsent) {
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
	if !errors.Is(err, ErrIMAPValidity) || !errors.Is(err, contracts.ErrConnectorUnsent) {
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
	if !errors.Is(err, ErrIMAPFlagNotKept) || !errors.Is(err, contracts.ErrConnectorUnsent) {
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
	if !errors.Is(err, contracts.ErrConnectorUnsent) || errors.As(err, &unknown) {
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
	if errors.Is(err, contracts.ErrConnectorUnsent) {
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
	if errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatal("a cut connection was reported as not applied")
	}
}

func TestIMAPSnoozeIsRefusedBeforeAnyConnection(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	config, a, message, _ := imapWriteMailbox(t, fake)
	before := fake.connected()

	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	call := editCall(t, config, mailbox.FolderInbox, map[string]string{paramIDs: message.ID, paramUntil: until})
	_, err := snooze(t.Context(), a, call)
	if !errors.Is(err, ErrIMAPNoSnooze) || !errors.Is(err, contracts.ErrConnectorUnsent) {
		t.Fatalf("snooze = %v, want ErrIMAPNoSnooze", err)
	}
	if fake.connected() != before {
		t.Fatal("a refused snooze opened a connection")
	}
}

func TestIMAPUserLabelIsRefusedByThePlanner(t *testing.T) {
	if _, err := planIMAP(mailbox.Change{Add: []string{"Label_42"}}); !errors.Is(err, ErrIMAPNoLabel) {
		t.Fatalf("planIMAP of a user label = %v, want ErrIMAPNoLabel", err)
	}
}
