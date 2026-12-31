package mail

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestIMAPFlagsAreFetchedForKnownUIDsInBatches(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setCondstore()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	var last uint32
	for index := range imapFlagBatch + 50 {
		last = fake.add(inbox, fakeRawFrom("alice@example.test", fmt.Sprintf("Batch %03d", index), "hi"))
	}
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	syncIMAP(t, a)
	syncIMAP(t, a)
	fake.setFlags(inbox, last, imapFlagSeen)
	subject := fmt.Sprintf("Batch %03d", imapFlagBatch+49)
	if got := bySubject(t, syncIMAP(t, a))[subject].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels of the last UID after its flag change = %v, want UNREAD removed", got)
	}
	if got := fake.sent("UID FETCH 1:*"); got != 0 {
		t.Fatalf("a flag fetch over 1:* was sent %d times", got)
	}
	commands := fake.commandsContaining("(UID FLAGS)")
	if len(commands) < 3 {
		t.Fatalf("flag fetches = %d, want at least one per batch over two passes", len(commands))
	}
	for _, command := range commands {
		set := strings.Fields(command)[2]
		if size := len(strings.Split(set, ",")); size > imapFlagBatch {
			t.Fatalf("a flag fetch named %d UIDs, want at most %d", size, imapFlagBatch)
		}
	}
}

func TestIMAPFlagReadFailureIsReturnedAndTheFlagArrivesNextPass(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setCondstore()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Flagged once", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	id := bySubject(t, syncIMAP(t, a))["Flagged once"].ID
	path := filepath.Join(a.root, storedMessagesDir, id+".json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fake.setFlags(inbox, uid, imapFlagSeen)
	fake.setFlagHook(func() {
		fake.setFlagHook(nil)
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Error(err)
		}
	})
	var unreadable *unreadableStoredMessageError
	if _, err := passIMAP(t, a); !errors.As(err, &unreadable) {
		t.Fatalf("pass with an unreadable message = %v, want unreadableStoredMessageError", err)
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := bySubject(t, syncIMAP(t, a))["Flagged once"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels = %v on the next pass, want UNREAD removed", got)
	}
}

func TestIMAPRemovalFailureIsRetriedOnTheNextPass(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	gone := fake.add(inbox, fakeRawFrom("alice@example.test", "Expunged", "bye"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	id := bySubject(t, syncIMAP(t, a))["Expunged"].ID
	fake.remove(inbox, gone)
	failures := 1
	a.files.Remove = func(store *os.Root, path string) error {
		if failures > 0 && filepath.Base(path) == id+".json" {
			failures--
			return errors.New("disk busy")
		}
		return store.Remove(path)
	}
	lib, err := passIMAP(t, a)
	if err == nil {
		t.Fatal("pass with a failing removal = nil, want an error")
	}
	if _, found := bySubject(t, lib)["Expunged"]; !found {
		t.Fatal("the entry was dropped although its removal failed")
	}
	if failures != 0 {
		t.Fatal("the injected removal failure was never hit")
	}
	if _, found := bySubject(t, syncIMAP(t, a))["Expunged"]; found {
		t.Fatal("the vanished entry survived the next pass")
	}
}

func TestIMAPFolderRemovalFailureIsRetriedOnTheNextPass(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	archive := fake.addFolder("Archive", `\HasNoChildren`)
	fake.add(archive, fakeRawFrom("alice@example.test", "Archived", "old"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	id := bySubject(t, syncIMAP(t, a))["Archived"].ID
	fake.dropFolder("Archive")
	failures := 1
	a.files.Remove = func(store *os.Root, path string) error {
		if failures > 0 && filepath.Base(path) == id+".json" {
			failures--
			return errors.New("disk busy")
		}
		return store.Remove(path)
	}
	if _, err := passIMAP(t, a); err == nil {
		t.Fatal("pass with a failing folder removal = nil, want an error")
	}
	if failures != 0 {
		t.Fatal("the injected removal failure was never hit")
	}
	if _, found := bySubject(t, syncIMAP(t, a))["Archived"]; found {
		t.Fatal("a message of the absent folder survived the next pass")
	}
}

func TestIMAPFlagsNotAppliedAreReadAgainOnTheNextPass(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.setCondstore()
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	uid := fake.add(inbox, fakeRawFrom("alice@example.test", "Raced", "hi"))
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	id := bySubject(t, syncIMAP(t, a))["Raced"].ID
	fake.setFlags(inbox, uid, imapFlagSeen)
	fake.setFlagHook(func() {
		fake.setFlagHook(nil)
		if err := a.guards.of(a.root).mutate([]string{id}, func() error { return nil }); err != nil {
			t.Error(err)
		}
	})
	if got := bySubject(t, syncIMAP(t, a))["Raced"].LabelIDs; !slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels = %v, want the concurrent local write to win this pass", got)
	}
	if got := bySubject(t, syncIMAP(t, a))["Raced"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels = %v on the next pass, want UNREAD removed", got)
	}
}

func TestIMAPEntryIsKeptWhenItsRemovalIsNotApplied(t *testing.T) {
	root := t.TempDir()
	lib := newLibrary(root, disk.OSFiles())
	if err := lib.Put(mailbox.Message{ID: "igone"}); err != nil {
		t.Fatal(err)
	}
	guard := newGuardTable(0).of(root)
	s := newIMAPSync(lib, mailbox.Exclusions{}, "", nil, guard, maxStoredMessages)
	s.observed = guard.now()
	if err := guard.mutate([]string{"igone"}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	vanished := &imapFolder{Known: map[uint32]string{7: "igone"}}
	if err := s.dropVanished(vanished, nil); err != nil {
		t.Fatal(err)
	}
	if _, kept := vanished.Known[7]; !kept {
		t.Fatal("dropVanished forgot a UID whose removal was not applied")
	}

	retired := &imapFolder{Retired: []string{"igone"}}
	if err := s.purgeRetired(retired); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(retired.Retired, []string{"igone"}) {
		t.Fatalf("Retired after a purge that was not applied = %v, want it kept", retired.Retired)
	}

	s.state.Folders = map[string]*imapFolder{"Archive": {Known: map[uint32]string{7: "igone"}}}
	if err := s.dropAbsent(nil); err != nil {
		t.Fatal(err)
	}
	if s.state.Folders["Archive"] == nil {
		t.Fatal("dropAbsent forgot a folder whose removal was not applied")
	}
	if !lib.Has("igone") {
		t.Fatal("the message was removed although the removal was not applied")
	}
}

func TestIMAPFlagChangeIsRefreshedWhileAnotherMessageHasNoBody(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	inbox := fake.addFolder("INBOX", `\HasNoChildren`)
	bodyless := fake.add(inbox, fakeRawFrom("alice@example.test", "No body", "x"))
	flagged := fake.add(inbox, fakeRawFrom("alice@example.test", "Flagged beside it", "y"))
	fake.dropBody(bodyless)
	a := imapAccount(t, imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf}), fakeIMAPPassword)
	if _, found := bySubject(t, syncIMAP(t, a))["No body"]; found {
		t.Fatal("a message without a body was stored")
	}
	fake.setFlags(inbox, flagged, imapFlagSeen)
	if got := bySubject(t, syncIMAP(t, a))["Flagged beside it"].LabelIDs; slices.Contains(got, mailbox.UnreadLabel) {
		t.Fatalf("labels = %v, want UNREAD removed although a UID has no body", got)
	}
}

func TestIMAPNonASCIIUserIsRefusedBeforeAnyConnection(t *testing.T) {
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	config := imapConfig(t, fake, securityTLS, map[string]string{
		settingFingerprint: fake.leaf,
		settingUser:        "lecteur-é",
		settingAddress:     "lecteur@example.test",
	})
	_, err := newAccount(config, "", nil, 0, imapSecrets{password: fakeIMAPPassword}, newGuardTable(0), disk.OSFiles(), time.Now)
	if !errors.Is(err, ErrIMAPNonASCII) {
		t.Fatalf("newAccount = %v, want ErrIMAPNonASCII", err)
	}
	if got := fake.connected(); got != 0 {
		t.Fatalf("connections = %d, want none", got)
	}
}

func TestIMAPWriteOperationsAreRefusedWithoutAnyChange(t *testing.T) {
	allowed := []string{operationDraft, operationAttach, operationDetach, operationDiscard, operationSlots, operationFollowup, operationDigest, operationDigestRemove, operationTriage, operationDayWrite, operationLink, operationUnlink, operationMark, operationLabel, operationMove, operationSnooze, operationRuleSet, operationRuleRemove, operationGroupRemove}
	fake := newFakeIMAP(t, true, false)
	fake.addFolder("INBOX", `\HasNoChildren`)
	config := imapConfig(t, fake, securityTLS, map[string]string{settingFingerprint: fake.leaf})
	conn := Connector()
	instance, err := conn.Build(t.Context(), config, imapSecrets{password: fakeIMAPPassword})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := os.MkdirAll(filepath.Join(config.Dir, config.Instance.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, config.Dir)

	var declared []string
	for _, spec := range conn.Operations() {
		if spec.Effect == contracts.EffectRead {
			continue
		}
		declared = append(declared, spec.Name)
		if slices.Contains(allowed, spec.Name) {
			continue
		}
		refuseWrite(t, instance, config.Instance, spec)
	}
	for _, name := range allowed {
		if !slices.Contains(declared, name) {
			t.Errorf("the permitted write %s is not a declared write operation", name)
		}
	}
	if got := fake.connected(); got != 0 {
		t.Fatalf("refused writes opened %d connections to the server, want 0", got)
	}
	if got := fake.sent(""); got != 0 {
		t.Fatalf("refused writes sent %d commands to the server, want 0", got)
	}
	if after := treeSnapshot(t, config.Dir); after != before {
		t.Fatalf("refused writes changed the local files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func refuseWrite(t *testing.T, instance *connector.Instance, target contracts.ConnectorName, spec connector.OperationSpec) {
	t.Helper()
	call := connector.OperationCall{Target: target, Values: make(map[string]string), Paths: make(map[string]connector.ScopedPath)}
	fillRequiredParams(t, &call, spec)
	_, err := instance.Run(t.Context(), spec.Name, call)
	if !errors.Is(err, connector.ErrUnsent) || !errors.Is(err, ErrIMAPReadOnly) {
		t.Errorf("%s = %v, want ErrIMAPReadOnly wrapped in connector.ErrUnsent", spec.Name, err)
	}
}

func fillRequiredParams(t *testing.T, call *connector.OperationCall, spec connector.OperationSpec) {
	t.Helper()
	for _, param := range spec.Params {
		if !param.Required {
			continue
		}
		switch param.Role {
		case connector.ParamTarget:
		case connector.ParamScopedPath:
			path, err := connector.ParseScopedPath("INBOX")
			if err != nil {
				t.Fatal(err)
			}
			call.Paths[param.Name] = path
		case connector.ParamLocalSource:
			t.Fatalf("%s needs a local source, which the table does not provide", spec.Name)
		case connector.ParamLocalSink, connector.ParamValue:
			call.Values[param.Name] = "x"
			if param.Name == paramUntil {
				call.Values[param.Name] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			}
		}
	}
}

func treeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}
