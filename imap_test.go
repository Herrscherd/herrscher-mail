package mail

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	imapTestSecret = "hunter2-never-printed"
)

func imapAccount(t *testing.T, config connector.Config, password string) *account {
	t.Helper()
	a, err := newAccount(config, "", nil, 0, imapSecrets{password: password}, newGuardTable(0), disk.OSFiles(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func passIMAP(t *testing.T, a *account) (*library, error) {
	t.Helper()
	if err := os.MkdirAll(a.root, 0o700); err != nil {
		t.Fatal(err)
	}
	passErr := a.sync(t.Context())
	lib, err := a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	return lib, passErr
}

func syncIMAP(t *testing.T, a *account) *library {
	t.Helper()
	lib, err := passIMAP(t, a)
	if err != nil {
		t.Fatalf("pass = %v, want nil", err)
	}
	return lib
}

func bySubject(t *testing.T, lib *library) map[string]mailbox.Message {
	t.Helper()
	messages := make(map[string]mailbox.Message)
	listed := lib.List()
	for index := range listed {
		messages[listed[index].Subject] = listed[index]
	}
	return messages
}

func fakeRawFrom(from, subject, body string) string {
	return fmt.Sprintf("From: %s\r\nTo: reader@example.test\r\nSubject: %s\r\nDate: Fri, 02 Jan 2026 10:00:00 +0000\r\nMessage-ID: <%s@example.test>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, subject, subject, body)
}

func TestIMAPPassStoresLabelsUnreadStarredAndSpecialUse(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	sent := fake.addFolder("Sent", `\HasNoChildren \Sent`)
	projects := fake.addFolder("Projets &AOk-", `\HasNoChildren`)
	fake.addFolder("Dossiers", `\Noselect`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Bienvenue", "hello"))
	fake.add(inbox, fakeRawFrom("alice@example.test", "Lu", "read"), imapFlagSeen)
	fake.add(sent, fakeRawFrom("reader@example.test", "Envoyé", "sent"), imapFlagSeen, imapFlagFlagged)
	fake.add(projects, fakeRawFrom("alice@example.test", "Projet", "plan"), imapFlagSeen)

	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	messages := bySubject(t, lib)
	if len(messages) != 4 {
		t.Fatalf("stored %d messages, want 4 (the \\Noselect folder is not read)", len(messages))
	}
	if got := messages["Bienvenue"].LabelIDs; !slices.Contains(got, mailbox.InboxLabel) || !slices.Contains(got, mailbox.UnreadLabel) || slices.Contains(got, mailbox.StarredLabel) {
		t.Fatalf("labels of an unread INBOX message = %v, want INBOX and UNREAD only", got)
	}
	if got := messages["Lu"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels of a seen message = %v, want no UNREAD", got)
	}
	if got := messages["Envoyé"].LabelIDs; !slices.Contains(got, mailbox.SentLabel) || !slices.Contains(got, mailbox.StarredLabel) || slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels of a flagged Sent message = %v, want SENT and STARRED", got)
	}
	if got := messages["Projet"].LabelIDs; !slices.Equal(got, []string{"folder:Projets &AOk-"}) {
		t.Fatalf("labels of a user folder message = %v, want its folder label", got)
	}
	var labels []mailbox.Label
	if _, err := lib.ReadJSON(disk.LabelsFile, &labels); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(labels, func(label mailbox.Label) bool {
		return label.ID == "folder:Projets &AOk-" && label.Name == "Projets é" && label.Type == "user"
	}) {
		t.Fatalf("labels = %+v, want the user folder decoded as Projets é", labels)
	}
}

func TestIMAPWithoutAPinnedFingerprintASelfSignedCertificateIsRefused(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, nil), fakeIMAPPassword)
	_, err := passIMAP(t, a)
	var certificate *imapCertificateError
	if !errors.As(err, &certificate) {
		t.Fatalf("pass = %v, want a certificate error", err)
	}
	if got := fake.sent("LOGIN"); got != 0 {
		t.Fatalf("LOGIN sent %d times before the certificate was accepted, want 0", got)
	}
}

func TestIMAPPinnedFingerprintAcceptsTheServerAndRefusesAnotherCertificate(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Pinned", "ok"))

	accepted := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if _, ok := bySubject(t, syncIMAP(t, accepted))["Pinned"]; !ok {
		t.Fatal("the pinned server did not sync its message")
	}

	wrong := strings.Repeat("ab", 32)
	refused := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: wrong}), fakeIMAPPassword)
	_, err := passIMAP(t, refused)
	var certificate *imapCertificateError
	if !errors.As(err, &certificate) || certificate.seen != fake.leaf {
		t.Fatalf("pass = %v, want a certificate error showing the seen fingerprint %s", err, fake.leaf)
	}
	if got := fake.sent("LOGIN"); got != 1 {
		t.Fatalf("LOGIN sent %d times, want 1 from the accepted pass only", got)
	}
}

func TestIMAPSTARTTLSMissingFromTheServerIsRefusedBeforeLogin(t *testing.T) {
	fake := newFakeIMAP(t, false, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securitySTARTTLS, nil), fakeIMAPPassword)
	err := withWatchdog(t, fake, func() error {
		_, passErr := passIMAP(t, a)
		return passErr
	})
	if !errors.Is(err, ErrIMAPNoSTARTTLS) {
		t.Fatalf("pass = %v, want ErrIMAPNoSTARTTLS", err)
	}
	if got := fake.sent("LOGIN"); got != 0 {
		t.Fatalf("LOGIN sent %d times, want 0", got)
	}
}

func TestIMAPSTARTTLSWithAPinSyncs(t *testing.T) {
	fake := newFakeIMAP(t, false, true)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "Upgraded", "ok"))
	a := imapAccount(t, imapConfig(t, fake, securitySTARTTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if _, ok := bySubject(t, syncIMAP(t, a))["Upgraded"]; !ok {
		t.Fatal("the STARTTLS session did not sync its message")
	}
}

func TestIMAPDataSentBeforeTheTLSHandshakeIsRefused(t *testing.T) {
	fake := newFakeIMAP(t, false, true)
	fake.setInjectPlain(true)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securitySTARTTLS, nil), fakeIMAPPassword)
	if _, err := passIMAP(t, a); !errors.Is(err, ErrIMAPPlaintext) {
		t.Fatalf("pass = %v, want ErrIMAPPlaintext", err)
	}
	if got := fake.sent("LOGIN"); got != 0 {
		t.Fatalf("LOGIN sent %d times, want 0", got)
	}
}

func TestIMAPPasswordIsNeverInAnErrorEvenWhenTheServerEchoesIt(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setEchoPassword(true)
	fake.addFolder("INBOX", `\HasNoChildren`)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), imapTestSecret)
	_, err := passIMAP(t, a)
	if !errors.Is(err, ErrIMAPLogin) {
		t.Fatalf("pass = %v, want ErrIMAPLogin", err)
	}
	if strings.Contains(err.Error(), imapTestSecret) {
		t.Fatalf("error %q shows the password", err)
	}
}

func TestIMAPExcludedMessageIsDecidedOnHeadersBeforeItsBodyIsFetched(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	promo := fake.add(inbox, fakeRawFrom("promo@newsletter.test", "Promo", "buy"))
	kept := fake.add(inbox, fakeRawFrom("alice@example.test", "Kept", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingExclude: "newsletter.test", settingFingerprint: fake.leaf}), fakeIMAPPassword)
	messages := bySubject(t, syncIMAP(t, a))
	if _, found := messages["Promo"]; found {
		t.Fatal("an excluded message was stored")
	}
	if _, found := messages["Kept"]; !found {
		t.Fatal("a kept message was not stored")
	}
	if got := fake.bodiesFetched(); !slices.Equal(got, []uint32{kept}) {
		t.Fatalf("bodies fetched for UIDs %v, want only %d (excluded UID %d must not be downloaded)", got, kept, promo)
	}
}

func TestIMAPCopyKeepsOneEntryPerFolderAndMoveRemovesTheSource(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	archive := fake.addFolder("Archive", `\HasNoChildren`)
	raw := fakeRawFrom("alice@example.test", "Déplacé", "same bytes")
	source := fake.add(inbox, raw)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	lib := syncIMAP(t, a)
	if got := len(lib.Identifiers()); got != 1 {
		t.Fatalf("entries before the copy = %d, want 1", got)
	}

	fake.add(archive, raw)
	lib = syncIMAP(t, a)
	if got := len(lib.Identifiers()); got != 2 {
		t.Fatalf("entries after the copy = %d, want 2: a copy in another folder is a separate entry", got)
	}

	fake.add(archive, raw)
	fake.remove(inbox, source)
	lib = syncIMAP(t, a)
	if got := len(lib.Identifiers()); got != 2 {
		t.Fatalf("entries after the move = %d, want the source removed and the copies kept", got)
	}
	for _, message := range lib.List() {
		if slices.Contains(message.LabelIDs, mailbox.InboxLabel) {
			t.Fatalf("message %s still in INBOX after its source was moved away", message.ID)
		}
	}
}

func TestIMAPPartialListingDeletesNothing(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	first := fake.add(inbox, fakeRawFrom("alice@example.test", "First", "1"))
	fake.add(inbox, fakeRawFrom("alice@example.test", "Second", "2"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if got := len(syncIMAP(t, a).Identifiers()); got != 2 {
		t.Fatalf("entries after the first pass = %d, want 2", got)
	}

	fake.remove(inbox, first)
	fake.setFailSearch(true)
	lib, err := passIMAP(t, a)
	if err == nil {
		t.Fatal("pass with a refused SEARCH = nil, want an error")
	}
	if got := len(lib.Identifiers()); got != 2 {
		t.Fatalf("entries after a partial listing = %d, want 2: nothing is deleted without a complete listing", got)
	}

	fake.setFailSearch(false)
	if got := len(syncIMAP(t, a).Identifiers()); got != 1 {
		t.Fatalf("entries after a complete listing = %d, want the vanished message removed", got)
	}
}

func TestIMAPUIDValidityChangeKeepsTheOldEntriesUntilTheRereadIsComplete(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	fake.add(inbox, fakeRawFrom("alice@example.test", "One", "1"))
	fake.add(inbox, fakeRawFrom("alice@example.test", "Two", "2"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	before := syncIMAP(t, a).Identifiers()

	fake.setValidity(inbox, 2)
	fake.setFailSearch(true)
	lib, err := passIMAP(t, a)
	if err == nil {
		t.Fatal("pass with a refused SEARCH = nil, want an error")
	}
	if got := lib.Identifiers(); len(got) != 2 || !slices.Equal(sorted(got), sorted(before)) {
		t.Fatalf("entries during a failed re-read = %v, want the old entries %v kept", got, before)
	}

	fake.setFailSearch(false)
	after := syncIMAP(t, a).Identifiers()
	if len(after) != 2 {
		t.Fatalf("entries after the re-read = %d, want 2", len(after))
	}
	for _, identity := range after {
		if slices.Contains(before, identity) {
			t.Fatalf("entry %s from the old UIDVALIDITY epoch survived the complete re-read", identity)
		}
	}
}

func TestIMAPPassIsBoundedAndTheNextPassResumes(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	for index := range imapPassMessages + 50 {
		fake.add(inbox, fakeRawFrom("alice@example.test", fmt.Sprintf("Message %d", index), "body"))
	}
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	first := bySubject(t, syncIMAP(t, a))
	if got := len(first); got != imapPassMessages {
		t.Fatalf("entries after the first bounded pass = %d, want %d", got, imapPassMessages)
	}
	if _, ok := first["Message 249"]; !ok {
		t.Fatal("the first bounded pass did not keep the newest messages")
	}
	if _, ok := first["Message 0"]; ok {
		t.Fatal("the first bounded pass kept the oldest message before the newest ones")
	}
	if got := len(syncIMAP(t, a).Identifiers()); got != imapPassMessages+50 {
		t.Fatalf("entries after the resumed pass = %d, want %d", got, imapPassMessages+50)
	}
}

func TestIMAPFlagChangesAreRefreshedWithCondstore(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setCondstore()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Flagged later", "x"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if got := bySubject(t, syncIMAP(t, a))["Flagged later"].LabelIDs; !slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels before the change = %v, want UNREAD", got)
	}

	fake.setFlags(inbox, uid, imapFlagSeen)
	if got := bySubject(t, syncIMAP(t, a))["Flagged later"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels after the \\Seen change = %v, want UNREAD removed", got)
	}
}

func TestIMAPChangesAreRefusedBeforeAnyNetworkCall(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, nil), fakeIMAPPassword)
	if _, err := a.edit(t.Context(), connector.OperationCall{}, nil); !errors.Is(err, connector.ErrUnsent) || !errors.Is(err, ErrIMAPReadOnly) {
		t.Fatalf("edit = %v, want ErrIMAPReadOnly wrapped in connector.ErrUnsent", err)
	}
	if _, err := a.outbox().queue(t.Context(), nil, connector.OperationCall{}, time.Now()); !errors.Is(err, connector.ErrUnsent) || !errors.Is(err, ErrIMAPReadOnly) {
		t.Fatalf("queue = %v, want ErrIMAPReadOnly wrapped in connector.ErrUnsent", err)
	}
	if got := len(fake.bodiesFetched()) + fake.sent(""); got != 0 {
		t.Fatalf("the refused writes reached the server %d times", got)
	}
}

func TestIMAPSettingsAreChecked(t *testing.T) {
	base := map[string]string{settingHost: "127.0.0.1", settingUser: fakeIMAPUser}
	cases := []struct {
		name  string
		patch map[string]string
		want  error
	}{
		{"no security", map[string]string{settingSecurity: "none"}, ErrIMAPInsecure},
		{"plain security", map[string]string{settingSecurity: "plain"}, ErrIMAPInsecure},
		{"bad fingerprint", map[string]string{settingFingerprint: "abc"}, ErrIMAPFingerprint},
		{"bad port", map[string]string{settingPort: "70000"}, ErrIMAPSetting},
		{"no host", map[string]string{settingHost: ""}, ErrIMAPSetting},
		{"alias that is not an address", map[string]string{settingAliases: "contact@example.test, contact"}, ErrIMAPAliases},
		{"alias with a display name", map[string]string{settingAliases: "Contact <contact@example.test>"}, ErrIMAPAliases},
		{"no user", map[string]string{settingUser: ""}, ErrIMAPSetting},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := withSettings(base, tc.patch)
			_, err := parseIMAPSettings(contracts.PluginConfig{Settings: settings})
			if !errors.Is(err, tc.want) {
				t.Fatalf("parseIMAPSettings = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestIMAPSettingsDefaultPortsAndAddress(t *testing.T) {
	implicit, err := parseIMAPSettings(contracts.PluginConfig{Settings: map[string]string{settingHost: "127.0.0.1", settingUser: fakeIMAPUser}})
	if err != nil || implicit.port != defaultTLSPort || implicit.security != securityTLS || implicit.address != fakeIMAPUser {
		t.Fatalf("tls defaults = %+v, %v", implicit, err)
	}
	starttls, err := parseIMAPSettings(contracts.PluginConfig{Settings: map[string]string{settingHost: "127.0.0.1", settingUser: fakeIMAPUser, settingSecurity: securitySTARTTLS}})
	if err != nil || starttls.port != defaultSTARTTLSPort {
		t.Fatalf("starttls defaults = %+v, %v", starttls, err)
	}
}

func withSettings(base, patch map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(patch))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range patch {
		merged[key] = value
	}
	return merged
}

func sorted(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}
