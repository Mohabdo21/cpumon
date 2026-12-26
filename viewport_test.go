package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFitRows(t *testing.T) {
	const frame = "a\nb\nc\nd\nfooter\n"
	for _, tt := range []struct {
		name       string
		rows       int
		offset     int
		want       []string
		status     string
		wantOffset int
	}{
		{"unknown height", 0, 3, []string{"a", "b", "c", "d", "footer"}, "", 0},
		{"exact fit", 5, 2, []string{"a", "b", "c", "d", "footer"}, "", 0},
		{"top", 4, 0, []string{"a", "b", "c"}, "Lines 1-3 of 4", 0},
		{"scrolled", 3, 1, []string{"b", "c"}, "Lines 2-3 of 4", 1},
		{"past the end", 3, 99, []string{"c", "d"}, "Lines 3-4 of 4", 2},
		{"before the start", 3, -1, []string{"a", "b"}, "Lines 1-2 of 4", 0},
		{"one row", 1, 0, nil, "of 4", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, offset := fitRows(frame, tt.rows, tt.offset)
			lines := strings.Split(out, "\n")
			if tt.status != "" {
				if len(lines) != tt.rows || !strings.Contains(lines[len(lines)-1], tt.status) {
					t.Fatalf("rows = %q; want %d ending with %q", lines, tt.rows, tt.status)
				}
				lines = lines[:len(lines)-1]
			}
			if !slices.Equal(lines, tt.want) || offset != tt.wantOffset {
				t.Fatalf("got %q at %d, want %q at %d", lines, offset, tt.want, tt.wantOffset)
			}
		})
	}
}

func TestWatchKeysScroll(t *testing.T) {
	stdin, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() {
		os.Stdin = orig
		_ = writer.Close()
		_ = stdin.Close()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scroll := make(chan int)
	stop := watchKeys(ctx, cancel, scroll)

	// A bare A or B, left/right arrows, F2 and Shift+F2 must neither scroll nor quit.
	if _, err := writer.WriteString("jkAB\x1b[C\x1bOQ\x1b[1;2Q\x1b[B\x1b[Aq"); err != nil {
		t.Fatal(err)
	}
	var got []int
	deadline := time.After(5 * time.Second)
	for ctx.Err() == nil {
		select {
		case lines := <-scroll:
			got = append(got, lines)
		case <-ctx.Done():
		case <-deadline:
			t.Fatalf("q did not quit; scroll steps so far %v", got)
		}
	}
	stop()
	if want := []int{1, -1, 1, -1}; !slices.Equal(got, want) {
		t.Fatalf("scroll steps = %v, want %v", got, want)
	}
}

func TestNextKey(t *testing.T) {
	for input, want := range map[string][]string{
		"q":               {"q"},
		"\x1bOQq":         {"\x1bOQ", "q"},
		"\x1b[1;2Qq":      {"\x1b[1;2Q", "q"},
		"\x1b[B":          {"\x1b[B"},
		"\x1bq":           {"q"},
		"\x1b\x1b[A":      {"\x1b[A"},
		"\x1b[1\x03":      {"\x03"},
		"\x1b[3~j\x1b[[B": {"\x1b[3~", "j", "\x1b[[", "B"},
	} {
		var got []string
		var key, seq string
		for i := range len(input) {
			if key, seq = nextKey(seq, input[i]); key != "" {
				got = append(got, key)
			}
		}
		if !slices.Equal(got, want) || seq != "" {
			t.Errorf("keys for %q = %q (pending %q), want %q", input, got, seq, want)
		}
	}
}
