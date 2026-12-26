package mail

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const imapShortTimeout = 300 * time.Millisecond

func withWatchdog(t *testing.T, fake *fakeIMAP, call func() error) error {
	t.Helper()
	const limit = 3 * time.Second
	result := make(chan error, 1)
	go func() { result <- call() }()
	select {
	case err := <-result:
		return err
	case <-time.After(limit):
		t.Fatalf("the call did not return within %v; last command received by the fake server: %s", limit, fake.lastCommand())
		return nil
	}
}

func imapSettingsOf(t *testing.T, a *account) *imapSettings {
	t.Helper()
	provider, ok := a.provider.(*imapProvider)
	if !ok {
		t.Fatal("the account is not an IMAP account")
	}
	return &provider.settings
}

func shortTimeouts(t *testing.T, a *account) {
	t.Helper()
	imapSettingsOf(t, a).timeouts = imapTimeouts{handshake: imapShortTimeout, command: imapShortTimeout}
}

func TestIMAPExclusionJudgesTheAddressesBeyondACutHeader(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.setHeaderCut(imapHeaderKeep)
	pad := "X-Pad: " + strings.Repeat("a", imapHeaderKeep) + "\r\n"
	fake.add(inbox, pad+fakeRawFrom("promo@newsletter.test", "Promo", "buy"))
	kept := fake.add(inbox, pad+fakeRawFrom("alice@example.test", "Kept", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingExclude: "newsletter.test", settingFingerprint: fake.leaf}), fakeIMAPPassword)
	messages := bySubject(t, syncIMAP(t, a))
	if _, found := messages["Promo"]; found {
		t.Fatal("a message from an excluded sender past the cut header was stored")
	}
	if _, found := messages["Kept"]; !found {
		t.Fatal("a kept message past the cut header was not stored")
	}
	if got := fake.bodiesFetched(); !slices.Equal(got, []uint32{kept}) {
		t.Fatalf("bodies fetched for UIDs %v, want only %d", got, kept)
	}
}

func TestIMAPExclusionWithoutAHeaderFetchesNoBody(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.setOmitHeader(true)
	fake.add(inbox, fakeRawFrom("promo@newsletter.test", "Promo", "buy"))
	fake.add(inbox, fakeRawFrom("alice@example.test", "Kept", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingExclude: "newsletter.test", settingFingerprint: fake.leaf}), fakeIMAPPassword)
	messages := bySubject(t, syncIMAP(t, a))
	if len(messages) != 0 {
		t.Fatalf("messages stored without any judgeable header: %v", messages)
	}
	if got := fake.bodiesFetched(); len(got) != 0 {
		t.Fatalf("bodies fetched for UIDs %v, want none", got)
	}
}

func TestIMAPFolderAbsentFromTheListingIsPurged(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	archive := fake.addFolder("Archive", `\HasNoChildren`)
	fake.add(archive, fakeRawFrom("alice@example.test", "Archived", "old"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if _, found := bySubject(t, syncIMAP(t, a))["Archived"]; !found {
		t.Fatal("the archived message was not stored by the first pass")
	}
	fake.dropFolder("Archive")
	if _, found := bySubject(t, syncIMAP(t, a))["Archived"]; found {
		t.Fatal("a message of a folder that left the server was kept locally")
	}
}

func TestIMAPFolderAbsentFromTheListingIsKeptUntilAPassCompletes(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	archive := fake.addFolder("Archive", `\HasNoChildren`)
	fake.addFolder("Suivi", `\HasNoChildren`)
	fake.add(archive, fakeRawFrom("alice@example.test", "Archived", "old"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	fake.dropFolder("Archive")
	fake.setFailSearch(true)
	failed, err := passIMAP(t, a)
	if err == nil {
		t.Fatal("pass with a refused SEARCH = nil, want an error")
	}
	if _, found := bySubject(t, failed)["Archived"]; !found {
		t.Fatal("a failed pass removed the message of an absent folder")
	}
	fake.setFailSearch(false)
	for index := range imapPassMessages {
		fake.add(inbox, fakeRawFrom("alice@example.test", fmt.Sprintf("Bulk%d", index), "hi"))
	}
	if _, found := bySubject(t, syncIMAP(t, a))["Archived"]; !found {
		t.Fatal("a pass that stopped on its budget removed the message of an absent folder")
	}
	if _, found := bySubject(t, syncIMAP(t, a))["Archived"]; found {
		t.Fatal("a complete pass kept the message of an absent folder")
	}
}

func TestIMAPListingWithoutINBOXDeletesNothing(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Kept", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	fake.dropFolder("INBOX")
	lib, err := passIMAP(t, a)
	if !errors.Is(err, ErrIMAPListing) {
		t.Fatalf("pass over an empty listing = %v, want ErrIMAPListing", err)
	}
	if got := len(lib.Identifiers()); got != 1 {
		t.Fatalf("entries after an empty listing = %d, want 1 (nothing deleted)", got)
	}
}

func TestIMAPEntryMissingFromTheLibraryIsReread(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Again", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	if err := lib.Remove(imapIdentity("INBOX", 1, uid)); err != nil {
		t.Fatal(err)
	}
	if _, found := bySubject(t, syncIMAP(t, a))["Again"]; !found {
		t.Fatal("a message known to the state but missing from the library was not read again")
	}
}

func TestIMAPHeldMessagesAreNotFetchedAgain(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Held", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	syncIMAP(t, a)
	if got := fake.bodiesFetched(); !slices.Equal(got, []uint32{uid}) {
		t.Fatalf("bodies fetched over two passes = %v, want %d once", got, uid)
	}
}

func TestIMAPFolderNameWithALineBreakIsSkipped(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.addFolder("Bad\r\nName", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Kept", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib, err := passIMAP(t, a)
	if !errors.Is(err, ErrIMAPFolderName) {
		t.Fatalf("pass = %v, want ErrIMAPFolderName", err)
	}
	if _, found := bySubject(t, lib)["Kept"]; !found {
		t.Fatal("the INBOX message was not stored next to a skipped folder")
	}
	var labels []mailbox.Label
	if _, err := lib.ReadJSON(disk.LabelsFile, &labels); err != nil {
		t.Fatal(err)
	}
	for _, label := range labels {
		if strings.ContainsAny(label.ID, "\r\n") {
			t.Fatalf("label %q carries a line break", label.ID)
		}
	}
}

func TestIMAPUserFolderNamedLikeASystemLabelKeepsItsOwnLabel(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	folder := fake.addFolder("UNREAD", `\HasNoChildren`)
	fake.add(folder, fakeRawFrom("alice@example.test", "Seen in a folder", "hi"), `\Seen`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	got := bySubject(t, syncIMAP(t, a))["Seen in a folder"].LabelIDs
	if !slices.Equal(got, []string{"folder:UNREAD"}) {
		t.Fatalf("labels = %v, want only the folder label folder:UNREAD", got)
	}
}

func TestIMAPBodyMissingForAUIDIsSkippedNotStored(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Bodiless", "hi"))
	fake.dropBody(uid)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib, err := passIMAP(t, a)
	if err != nil {
		t.Fatalf("pass = %v, want nil", err)
	}
	if _, found := bySubject(t, lib)["Bodiless"]; found {
		t.Fatal("a message whose body the server did not return was stored")
	}
}

func TestIMAPModseqGoingBackwardRefreshesEveryFlag(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setCondstore()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Flagged later", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	fake.setModseq(10)
	syncIMAP(t, a)
	incremental := "UID FETCH " + uidSet([]uint32{uid}) + " (UID FLAGS) (CHANGEDSINCE"
	before := fake.sent(incremental)
	fake.setModseq(2)
	fake.setFlags(inbox, uid, `\Seen`)
	lib, err := passIMAP(t, a)
	if got := fake.sent(incremental) - before; got != 0 {
		t.Fatalf("a flag fetch with CHANGEDSINCE was sent %d times under a rewound modseq, want none", got)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := bySubject(t, lib)["Flagged later"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels = %v after a flag change under a rewound modseq, want no UNREAD", got)
	}
}

func TestIMAPStatusTextKeepsItsCodeAndItsRemainder(t *testing.T) {
	c := &imapConn{reader: bufio.NewReader(strings.NewReader("* OK [UIDVALIDITY 7] Dossier (vide) \"x\" fin\r\n")), left: imapCommandBytes}
	line, err := c.readLine()
	if err != nil {
		t.Fatal(err)
	}
	code := responseCode(line)
	if code.name != "UIDVALIDITY" || code.argument != "7" {
		t.Fatalf("response code = %+v, want UIDVALIDITY 7", code)
	}
	if got := line[len(line)-1].text; got != `Dossier (vide) "x" fin` {
		t.Fatalf("status remainder = %q", got)
	}
}

func TestIMAPStatusTextOverItsLimitIsRefused(t *testing.T) {
	long := "* OK " + strings.Repeat("a", imapMaxQuoted+1) + "\r\n"
	c := &imapConn{reader: bufio.NewReader(strings.NewReader(long)), left: imapCommandBytes}
	if _, err := c.readLine(); !errors.Is(err, ErrIMAPOversized) {
		t.Fatalf("readLine = %v, want ErrIMAPOversized", err)
	}
}

func TestIMAPHostileServerCannotSendEndlessLines(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { closeQuietly(client); closeQuietly(server) })
	go func() {
		reader := bufio.NewReader(server)
		if _, err := reader.ReadString('\n'); err != nil {
			return
		}
		for range imapMaxLines + 10 {
			if _, err := io.WriteString(server, "* 1 EXISTS\r\n"); err != nil {
				return
			}
		}
	}()
	c := &imapConn{raw: client, conn: client, reader: bufio.NewReader(client), stop: func() bool { return true }, command: 5 * time.Second}
	err := withWatchdog(t, nil, func() error {
		_, runErr := c.run("NOOP")
		return runErr
	})
	if !errors.Is(err, ErrIMAPOversized) {
		t.Fatalf("run = %v, want ErrIMAPOversized after the line cap", err)
	}
}

func TestIMAPHostileServerCannotSendEndlessValues(t *testing.T) {
	line := "* " + strings.Repeat("a ", imapMaxValues+10) + "\r\n"
	c := &imapConn{reader: bufio.NewReader(strings.NewReader(line)), left: imapCommandBytes}
	if _, err := c.readLine(); !errors.Is(err, ErrIMAPOversized) {
		t.Fatalf("readLine = %v, want ErrIMAPOversized after the value cap", err)
	}
}

func TestIMAPSilentGreetingTimesOutAsANetworkError(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	fake.setSilentGreeting(true)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	shortTimeouts(t, a)
	err := withWatchdog(t, fake, func() error {
		_, passErr := passIMAP(t, a)
		return passErr
	})
	if !errors.Is(err, ErrIMAPNetwork) {
		t.Fatalf("pass = %v, want ErrIMAPNetwork", err)
	}
}

func TestIMAPSilentCommandTimesOutAsANetworkError(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	fake.setSilentOn("UID SEARCH")
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	imapSettingsOf(t, a).timeouts = imapTimeouts{handshake: time.Minute, command: imapShortTimeout}
	err := withWatchdog(t, fake, func() error {
		_, passErr := passIMAP(t, a)
		return passErr
	})
	if !errors.Is(err, ErrIMAPNetwork) {
		t.Fatalf("pass = %v, want ErrIMAPNetwork", err)
	}
}

func TestIMAPLogoutIsSentAfterASuccessfulPass(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	if got := fake.sent("LOGOUT"); got != 1 {
		t.Fatalf("LOGOUT sent %d times, want 1", got)
	}
}

func TestIMAPNonASCIIPasswordIsRefusedBeforeLogin(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), "mot-de-passe-é")
	if _, err := passIMAP(t, a); !errors.Is(err, ErrIMAPNonASCII) {
		t.Fatalf("pass = %v, want ErrIMAPNonASCII", err)
	}
	if got := fake.sent("LOGIN"); got != 0 {
		t.Fatalf("LOGIN sent %d times, want none", got)
	}
}

func TestIMAPLoginRefusesLineBreaks(t *testing.T) {
	c := &imapConn{}
	if err := c.login("user\r\nT9 LOGOUT", "pw"); !errors.Is(err, ErrIMAPSetting) {
		t.Fatalf("login = %v, want ErrIMAPSetting", err)
	}
}

func TestIMAPSettingsRefuseAnAddressThatIsNotAMailAddress(t *testing.T) {
	config := contracts.PluginConfig{Settings: map[string]string{
		settingHost:     "127.0.0.1",
		settingUser:     fakeIMAPUser,
		settingSecurity: securityTLS,
		settingAddress:  "pas une adresse",
	}}
	if _, err := parseIMAPSettings(config); !errors.Is(err, ErrIMAPAddress) {
		t.Fatalf("parseIMAPSettings = %v, want ErrIMAPAddress", err)
	}
}

func TestIMAPOwnAddressIsTheConfiguredOneWithoutAStateFile(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingAddress: "moi@example.test", settingFingerprint: fake.leaf}), fakeIMAPPassword)
	address, err := a.ownAddress()
	if err != nil {
		t.Fatal(err)
	}
	if address != "moi@example.test" {
		t.Fatalf("own address = %q, want the configured address", address)
	}
	if _, err := os.Stat(filepath.Join(a.root, syncFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync state stat = %v, want no state file", err)
	}
}

func TestIMAPRulesAreRefusedWithoutAnyLocalWrite(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if _, err := ruleSet(t.Context(), a, contracts.OperationCall{}); !errors.Is(err, ErrIMAPReadOnly) {
		t.Fatalf("ruleSet = %v, want ErrIMAPReadOnly", err)
	}
	if _, err := os.Stat(filepath.Join(a.root, disk.RulesFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rules file stat = %v, want none", err)
	}
}

func TestIMAPPeerAddressSearchIsRefused(t *testing.T) {
	config := contracts.ConnectorConfig{Kind: kindIMAP}
	if _, err := (metadataSearch{}).peer(t.Context(), config, imapSecrets{}); !errors.Is(err, ErrIMAPSearch) {
		t.Fatalf("peer = %v, want ErrIMAPSearch", err)
	}
}

func TestIMAPKindDeclaresTheSecretPassword(t *testing.T) {
	var password, user *contracts.ConnectorSetting
	kind := imapKind()
	for index := range kind.Settings {
		switch kind.Settings[index].Key {
		case settingPassword:
			password = &kind.Settings[index]
		case settingUser:
			user = &kind.Settings[index]
		}
	}
	if password == nil || !password.Secret || !password.Required {
		t.Fatalf("password setting = %+v, want a required secret", password)
	}
	if user == nil || !user.Required || user.Secret {
		t.Fatalf("user setting = %+v, want a required plain setting", user)
	}
}

func TestIMAPWindowIsNewestFirstAndSharedAcrossFolders(t *testing.T) {
	s := &imapSync{remaining: 2}
	if got := s.window([]uint32{1, 4, 2, 3}); !slices.Equal(got, []uint32{4, 3}) {
		t.Fatalf("window = %v, want the two newest UIDs [4 3]", got)
	}
	if got := s.window([]uint32{5}); len(got) != 0 {
		t.Fatalf("window after the budget = %v, want none", got)
	}
}

func FuzzIMAPReader(f *testing.F) {
	f.Add([]byte("* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n"))
	f.Add([]byte("* OK [UIDVALIDITY 1] x\r\n"))
	f.Add([]byte("* 1 FETCH (BODY[HEADER.FIELDS (FROM)]<0> {3}\r\nabc)\r\n"))
	f.Add([]byte("* LIST (\\HasNoChildren) \"/\" {4}\r\nINBOX\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &imapConn{reader: bufio.NewReader(bytes.NewReader(data))}
		for range 64 {
			c.left, c.values = imapCommandBytes, 0
			if _, err := c.readLine(); err != nil {
				return
			}
			if c.values > imapMaxValues {
				t.Fatalf("values = %d, above the cap %d", c.values, imapMaxValues)
			}
		}
	})
}

func TestIMAPBodyIsFetchedWithPeek(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Peeked", "body"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	if got := fake.plainBodyFetches(); len(got) != 0 {
		t.Errorf("bodies fetched without PEEK for UIDs %v, want none: such a fetch sets \\Seen", got)
	}
	if got := fake.bodiesFetched(); len(got) != 1 {
		t.Fatalf("bodies fetched with PEEK = %v, want one", got)
	}
}

func TestIMAPPurgeKeepsAnIdentityStillKnown(t *testing.T) {
	root := t.TempDir()
	lib := newLibrary(root, disk.OSFiles())
	const identity = "ikeep"
	if err := lib.Put(mailbox.Message{ID: identity}); err != nil {
		t.Fatal(err)
	}
	guard := newGuardTable(0).of(root)
	s := newIMAPSync(lib, mailbox.Exclusions{}, "", nil, guard, maxStoredMessages)
	s.observed = guard.now()
	state := &imapFolder{Known: map[uint32]string{7: identity}, Retired: []string{identity}}
	if err := s.purgeRetired(state); err != nil {
		t.Fatal(err)
	}
	if !lib.Has(identity) {
		t.Fatal("an identity still known was purged as retired")
	}
}

func TestIMAPUIDValidityChangeKeepsTheOldEntriesOfAFolderBeyondTheWindow(t *testing.T) {
	for _, room := range []int{0, 1} {
		t.Run(fmt.Sprintf("room for %d of 2", room), func(t *testing.T) {
			fake := newFakeIMAP(t, true, false)
			fake.addFolder("INBOX", `\HasNoChildren`)
			archive := fake.addFolder("Archive", `\HasNoChildren`)
			fake.add(archive, fakeRawFrom("alice@example.test", "One", "1"))
			fake.add(archive, fakeRawFrom("alice@example.test", "Two", "2"))
			a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
			before := syncIMAP(t, a).Identifiers()

			fake.setValidity(archive, 2)
			a.examinable = room
			narrow := syncIMAP(t, a)
			for _, identity := range before {
				if !narrow.Has(identity) {
					t.Fatalf("entry %s was removed, want it kept: the folder was not wholly re-read", identity)
				}
			}

			a.examinable = maxStoredMessages
			after := syncIMAP(t, a).Identifiers()
			if len(after) != 2 || slices.ContainsFunc(after, func(identity string) bool { return slices.Contains(before, identity) }) {
				t.Fatalf("entries after a whole re-read = %v, want two new ones and none of %v", after, before)
			}
		})
	}
}

func TestIMAPUIDValidityReturningToAnEarlierEpochKeepsItsEntry(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "One", "1"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	fake.setValidity(inbox, 2)
	fake.setFailSearch(true)
	if _, err := passIMAP(t, a); err == nil {
		t.Fatal("pass with a refused SEARCH = nil, want an error")
	}
	fake.setFailSearch(false)
	fake.setValidity(inbox, 1)
	if _, found := bySubject(t, syncIMAP(t, a))["One"]; !found {
		t.Fatal("a message whose UIDVALIDITY came back to an earlier epoch was dropped")
	}
}
