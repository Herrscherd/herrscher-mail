package disk

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestAnAbsentOutboxHoldsNoMessage(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	index, err := store.OutgoingIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(index.IDs) != 0 || len(index.Names) != 0 {
		t.Fatalf("index %+v from an absent outbox, want nothing", index)
	}
}

func TestAMessageSavedInTheOutboxIsReadBackUnchanged(t *testing.T) {
	store := New(t.TempDir(), OSFiles())
	record := mailbox.Outgoing{ID: "a1", State: mailbox.OutgoingQueued, MessageID: "m1", Draft: mailbox.Draft{Subject: "Bonjour"}}
	if err := store.SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	got, err := store.Outgoing("a1")
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	have, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, want) {
		t.Fatalf("read %s, want %s", have, want)
	}
	if ok, err := store.HasOutgoing("a1"); err != nil || !ok {
		t.Fatalf("HasOutgoing = %v, %v, want true", ok, err)
	}
}

func TestAnAbsentMessageIsAbsentAndAnInvalidIdentifierOpensNoFile(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	if _, err := store.Outgoing("missing"); !errors.Is(err, mailbox.ErrAbsent) {
		t.Fatalf("reading an absent message = %v, want ErrAbsent", err)
	}
	outside := filepath.Join(root, "secret.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Outgoing("../secret"); !errors.Is(err, mailbox.ErrAbsent) {
		t.Fatalf("reading an invalid identifier = %v, want ErrAbsent", err)
	}
	if ok, err := store.HasOutgoing("../secret"); ok || err != nil {
		t.Fatalf("HasOutgoing on an invalid identifier = %v, %v, want false, nil", ok, err)
	}
}

func TestACorruptOutgoingFileIsUnreadableAndKeptAsItIs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, outboxDir), DirMode); err != nil {
		t.Fatal(err)
	}
	garbage := []byte("{not json")
	path := filepath.Join(root, outboxDir, "a1.json")
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(root, OSFiles())
	_, err := store.Outgoing("a1")
	var unreadable *mailbox.UnreadableError
	if !errors.As(err, &unreadable) || unreadable.ID != "a1" {
		t.Fatalf("reading a corrupt message = %v, want UnreadableError for a1", err)
	}
	kept, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(kept, garbage) {
		t.Fatalf("corrupt file after read = %q, %v, want it untouched", kept, readErr)
	}
}

func TestTheOutboxListsValidIdentifiersSortedAndForeignNamesApart(t *testing.T) {
	root := t.TempDir()
	store := New(root, OSFiles())
	for _, id := range []string{"b2", "a1"} {
		if err := store.SaveOutgoing(mailbox.Outgoing{ID: id, State: mailbox.OutgoingQueued}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, outboxDir, "my notes.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	index, err := store.OutgoingIDs()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(index.IDs, []string{"a1", "b2"}) {
		t.Fatalf("IDs = %v, want a1 then b2", index.IDs)
	}
	if !slices.Equal(index.Names, []string{"my notes.json"}) {
		t.Fatalf("Names = %v, want my notes.json", index.Names)
	}
}
