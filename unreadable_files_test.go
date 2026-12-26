package mail

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestUnreadableFollowupsFileIsKeptByAWrite(t *testing.T) {
	root := t.TempDir()
	lib, err := openLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, disk.FollowupsFile)
	if err = os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = lib.updateFollowState(func(*mailbox.FollowState) bool { return true })
	if !errors.Is(err, ErrFollowupsUnreadable) {
		t.Fatalf("write over an unreadable follow-up file returned %v, want it reported", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "{not json" {
		t.Fatalf("follow-up file became %q, want the unreadable copy kept", raw)
	}
}

func TestUnreadableRulesFileIsKeptByAWrite(t *testing.T) {
	_, instance, _, config := ruleMailbox(t)
	if err := setRule(instance, config, "shop", "star", map[string]string{paramQuery: "Colis"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(instanceRoot(config), disk.RulesFile)
	corruptFile(t, config, disk.RulesFile)
	if err := setRule(instance, config, "other", "star", map[string]string{paramQuery: "Facture"}); !errors.Is(err, ErrRulesUnreadable) {
		t.Fatalf("rule set over an unreadable rules file returned %v, want it reported", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "{not json" {
		t.Fatalf("rules file became %q, want the unreadable copy kept", raw)
	}
}
