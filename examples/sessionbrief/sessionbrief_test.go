package sessionbrief

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBriefFailsSafe(t *testing.T) {
	if got := brief(filepath.Join(t.TempDir(), "does-not-exist")); got != "" {
		t.Fatalf("absent dir must yield empty, got %q", got)
	}
	if got := brief(t.TempDir()); got != "" {
		t.Fatalf("empty dir must yield empty, got %q", got)
	}
}

func TestBriefListsIndexAndRecentTitles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, at time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	write("index.md", "# Index\n", now)
	write("a.md", "# Ticket A\nbody", now.Add(-1*time.Hour))
	write("b.md", "# Ticket B\nbody", now.Add(-2*time.Hour))
	write("c.md", "no heading here", now.Add(-3*time.Hour))
	write("d.md", "# Ticket D\nbody", now.Add(-4*time.Hour)) // oldest of 4 non-index -> dropped, only top 3

	got := brief(dir)
	if !strings.Contains(got, "index.md") {
		t.Fatalf("missing index mention: %q", got)
	}
	for _, want := range []string{"Ticket A", "Ticket B", "c.md"} { // c.md has no heading -> falls back to filename
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in brief: %q", want, got)
		}
	}
	if strings.Contains(got, "Ticket D") {
		t.Fatalf("should only surface the 3 most recent, got %q", got)
	}
}

func TestBriefBounded(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("t%d.md", i)
		content := "# " + strings.Repeat("x", maxBriefBytes) + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := brief(dir); len(got) > maxBriefBytes+50 {
		t.Fatalf("brief not bounded: len=%d", len(got))
	}
}
