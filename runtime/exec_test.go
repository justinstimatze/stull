package runtime

import (
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/stull/spec"
)

func execCell(instructions string) spec.Cell {
	return spec.NewCell("replay", "exec", instructions,
		func(raw string) (string, bool) { return raw, raw != "" },
		func(string) bool { return true })
}

func TestExecModelSuccess(t *testing.T) {
	model := ExecModel(2*time.Second, 4000)
	got := model(execCell("echo hello; exit 0"), nil)
	if !strings.HasPrefix(got, "0\n") || !strings.Contains(got, "hello") {
		t.Fatalf("want exit 0 with output, got %q", got)
	}
}

func TestExecModelNonzeroExit(t *testing.T) {
	model := ExecModel(2*time.Second, 4000)
	got := model(execCell("echo oops; exit 3"), nil)
	if !strings.HasPrefix(got, "3\n") || !strings.Contains(got, "oops") {
		t.Fatalf("want exit 3 with output, got %q", got)
	}
}

// A missing binary is the realistic "can't start" case in practice: `sh`
// itself runs fine and reports the failure (conventionally exit 127), rather
// than exec.Command failing to find `sh` on PATH at all (defensively handled
// by the same fail-safe branch, but not independently hermetic to test).
func TestExecModelCommandNotFound(t *testing.T) {
	model := ExecModel(2*time.Second, 4000)
	got := model(execCell("nonexistentbinary123abc"), nil)
	if strings.HasPrefix(got, "0\n") {
		t.Fatalf("a missing binary must not encode as success, got %q", got)
	}
}

func TestExecModelTimeout(t *testing.T) {
	model := ExecModel(50*time.Millisecond, 4000)
	got := model(execCell("sleep 2"), nil)
	if !strings.HasPrefix(got, "1\n") || !strings.Contains(got, "timed out") {
		t.Fatalf("want a fail-safe timeout encoding, got %q", got)
	}
}

func TestExecModelBoundsOutput(t *testing.T) {
	model := ExecModel(2*time.Second, 100)
	got := model(execCell("yes x | head -c 5000"), nil)
	if len(got) > 200 {
		t.Fatalf("output not bounded: len=%d", len(got))
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("expected a truncation marker, got %q", got)
	}
}
