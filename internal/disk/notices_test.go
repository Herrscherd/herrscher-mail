package disk

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAnAbsentStoreHoldsNoNotice(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "absent"), OSFiles())
	state, err := store.Notices()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Pending) != 0 || len(state.Seen) != 0 {
		t.Fatalf("notices %+v from an absent store, want none", state)
	}
}

func TestAnUnreadableNoticesFileIsReported(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, noticesFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(root, OSFiles()).Notices(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("notices = %v, want ErrCorrupt", err)
	}
}
