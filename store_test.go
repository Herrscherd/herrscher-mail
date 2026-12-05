package mail

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestTheStoreRefusesIDsThatAreNotHexMessageIDs(t *testing.T) {
	s := store{root: t.TempDir()}
	if err := s.ensure(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../labels", "a/b", "", "XYZ", "0123456789abcdef0123456789abcdef0"} {
		if err := s.saveMessage(Message{ID: id}); !errors.Is(err, ErrNoMessage) {
			t.Errorf("saveMessage(%q) = %v, want ErrNoMessage", id, err)
		}
		if _, err := s.loadMessage(id); !errors.Is(err, ErrNoMessage) {
			t.Errorf("loadMessage(%q) = %v, want ErrNoMessage", id, err)
		}
	}
}

func TestAMissingMessageIsNoMessage(t *testing.T) {
	s := store{root: t.TempDir()}
	if _, err := s.loadMessage("abc"); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("loadMessage of an absent id = %v, want ErrNoMessage", err)
	}
}

func TestKeepNewestDropsTheOldestBeyondTheLimit(t *testing.T) {
	s := store{root: t.TempDir()}
	if err := s.ensure(); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index := range 5 {
		id := fmt.Sprintf("%x", index+1)
		if err := s.saveMessage(Message{ID: id, Date: base.Add(time.Duration(index) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.keepNewest(3); err != nil {
		t.Fatal(err)
	}
	if err := s.writeIndex(); err != nil {
		t.Fatal(err)
	}
	kept, err := s.messages()
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 3 {
		t.Fatalf("kept %d messages, want 3", len(kept))
	}
	for _, message := range kept {
		if message.ID == "1" || message.ID == "2" {
			t.Errorf("the oldest message %s survived the limit", message.ID)
		}
	}
}

func TestClipOfATextStartingInsideARuneCutsItToNothing(t *testing.T) {
	cut, truncated := clip("\x80\x80\x80", 1)
	if cut != "" || !truncated {
		t.Fatalf("clip = %q, %v, want nothing and truncated", cut, truncated)
	}
}

func TestClipNeverSplitsAUTF8Rune(t *testing.T) {
	cut, truncated := clip("ééé", 3)
	if cut != "é" || !truncated {
		t.Fatalf("clip = %q, %v, want the first rune and truncated", cut, truncated)
	}
	whole, truncated := clip("abc", 3)
	if whole != "abc" || truncated {
		t.Fatalf("clip of a text at its limit = %q, %v", whole, truncated)
	}
}

func TestMessagesAreReadFromTheIndexNotFromTheMessageFiles(t *testing.T) {
	s := store{root: t.TempDir()}
	if err := s.ensure(); err != nil {
		t.Fatal(err)
	}
	if err := s.saveMessage(Message{ID: "0a1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.writeIndex(); err != nil {
		t.Fatal(err)
	}
	if err := s.saveMessage(Message{ID: "0b2"}); err != nil {
		t.Fatal(err)
	}
	listed, err := s.messages()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != "0a1" {
		t.Fatalf("messages = %+v, want only the indexed message 0a1", listed)
	}
}
