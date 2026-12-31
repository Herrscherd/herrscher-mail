package textdiff

import (
	"errors"
	"strings"
	"testing"
)

func TestBetweenListsOnlyTheChangedLines(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
		want   string
	}{
		{"identical texts", "a\nb\n", "a\nb\n", ""},
		{"both empty", "", "", ""},
		{"one line replaced", "a\nb\nc\n", "a\nx\nc\n", "- b\n+ x"},
		{"line added at the end", "a\n", "a\nb\n", "+ b"},
		{"line removed at the start", "a\nb\n", "b\n", "- a"},
		{"everything added to an empty text", "", "a\nb", "+ a\n+ b"},
		{"everything removed", "a\nb\n", "", "- a\n- b"},
		{"interleaved changes", "a\nb\nc\nd\n", "a\nB\nc\nD\nE\n", "- b\n+ B\n- d\n+ D\n+ E"},
		{"CRLF equals LF", "a\r\nb\r\n", "a\nb\n", ""},
	}
	for _, tc := range cases {
		got, err := Between(tc.before, tc.after, 1<<16)
		if err != nil {
			t.Fatalf("%s: Between() error %v", tc.name, err)
		}
		if got.Text != tc.want || got.Cut {
			t.Errorf("%s: Between() = %q cut=%t, want %q", tc.name, got.Text, got.Cut, tc.want)
		}
	}
}

func TestBetweenCutsTheOutputAtTheLimit(t *testing.T) {
	before := strings.Repeat("old line\n", 50)
	after := strings.Repeat("new line\n", 50)
	got, err := Between(before, after, 64)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Cut {
		t.Fatalf("Between() cut = false, want true for an output above the limit")
	}
	if len(got.Text) > 64 {
		t.Fatalf("Between() returned %d bytes, want at most 64", len(got.Text))
	}
}

func TestBetweenRefusesMoreLinesThanTheBound(t *testing.T) {
	long := strings.Repeat("x\n", MaxLines+1)
	if _, err := Between(long, "", 1<<16); !errors.Is(err, ErrTooLong) {
		t.Fatalf("Between() on %d lines = %v, want ErrTooLong", MaxLines+1, err)
	}
	if _, err := Between("", long, 1<<16); !errors.Is(err, ErrTooLong) {
		t.Fatalf("Between() on the new side with %d lines = %v, want ErrTooLong", MaxLines+1, err)
	}
}

func TestBetweenAcceptsTheLineBound(t *testing.T) {
	text := strings.Repeat("x\n", MaxLines)
	if _, err := Between(text, text, 1<<16); err != nil {
		t.Fatalf("Between() on %d lines = %v, want no error", MaxLines, err)
	}
}
