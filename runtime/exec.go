package runtime

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/justinstimatze/stull/spec"
)

// ExecModel returns a Model that treats a cell's Instructions as a shell
// command line, runs it via `sh -c` bounded by timeout, and encodes the
// result as "<exit_code>\n<tail>" for the cell's Grammar to parse. Combined
// stdout+stderr is tail-bounded to maxOutputBytes before it ever leaves this
// function — the same discipline transcriptTail already applies to
// transcripts (maxTranscriptBytes), for the same reason: an unbounded capture
// is a footgun waiting for a chatty command.
//
// The command line is developer-authored (baked into a machine's own Go
// source at registration time), never derived from user or model input, so
// this is not a shell-injection surface — the same trust boundary as a
// Makefile target the author already runs by hand.
//
// Fail-safe, matching every other Model in this file: a command that times
// out, exits nonzero, or can't even start all encode as a nonzero exit code
// with the error as the tail — the machine's own fail path (a Grammar-parsed
// "fail: ..." term) handles it structurally rather than the hook going
// silent. This is a deliberate asymmetry with the dispatcher's own fail-open
// rule: the *hook* must never brick a session, but a gate whose check errored
// should still read as "blocked," not "silently passed" — those are
// different failure directions, and conflating them would make a Stop-gate
// meaningless.
func ExecModel(timeout time.Duration, maxOutputBytes int) Model {
	return func(c spec.Cell, _ *spec.Context) string {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		cmd := exec.CommandContext(ctx, "sh", "-c", c.Instructions)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		tail := boundedTail(out.String(), maxOutputBytes)

		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Sprintf("1\ntimed out after %s running %q", timeout, c.Instructions)
		}
		exitCode := 0
		if err != nil {
			exitCode = 1
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else if tail == "" {
				tail = err.Error() // the shell itself never ran (e.g. not on PATH) -> surface why
			}
		}
		return fmt.Sprintf("%d\n%s", exitCode, tail)
	}
}

// boundedTail keeps the last n bytes of s, marked if anything was cut — the
// same tail-keeps-recent-context choice transcriptTail makes, since a failing
// command's most useful lines are usually its last ones.
func boundedTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…(truncated)…\n" + s[len(s)-n:]
}
