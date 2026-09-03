// Package replaygate is a worked machine whose formal oracle is a program, not
// a model: a Stop-loop gated on a command's own exit code (e.g. `make
// replay`), refusing to stop while it is red. It is structurally identical to
// reviewloop — same TermIs/Block/fail-safe shape, same fuel bound — because
// spec.Cell doesn't care how a raw completion was produced (see
// runtime.ExecModel and spec.Cell.Check): the judge here is a subprocess
// instead of an LLM, fenced by exactly the same Grammar/Safety pipeline.
package replaygate

import (
	"strings"

	"github.com/justinstimatze/stull/sim"
	"github.com/justinstimatze/stull/spec"
)

// replay's Model is the literal string "exec" — a convention cmd/stull run's
// model dispatch checks to route this cell to runtime.ExecModel instead of
// runtime.AnthropicModel — and Instructions holds the shell command line
// instead of a system prompt. Grammar parses ExecModel's "<exit_code>\n<tail>"
// encoding into a term; the tail is folded directly into the "fail" term
// because CellResult never retains the raw completion (its own doc comment:
// "deliberately NOT retained"), so anything Block.Reason should show must
// already be inside the validated Term. Safety is trivial, same as
// reviewloop's assess: a pass/fail classification, not an action.
var replay = spec.NewCell(
	"replay", "exec", "make replay",
	func(raw string) (string, bool) {
		code, tail, ok := splitExecRaw(raw)
		if !ok {
			return "", false
		}
		if code == "0" {
			return "pass", true
		}
		return "fail: " + tail, true
	},
	func(string) bool { return true },
)

// splitExecRaw parses ExecModel's "<code>\n<tail>" encoding. A raw value with
// no newline is outside the language — ExecModel always emits one, so its
// absence means something upstream produced this raw string instead.
func splitExecRaw(raw string) (code, tail string, ok bool) {
	i := strings.IndexByte(raw, '\n')
	if i < 0 {
		return "", "", false
	}
	return raw[:i], raw[i+1:], true
}

// Machine builds the replay-gate statechart.
func Machine() spec.Machine {
	loop := spec.State{
		Name: "loop",
		On: []spec.Transition{
			{ // replay passed -> halt
				On: spec.Stop, To: "done",
				Guard: spec.TermIs("replay", "pass"),
				Do:    []spec.Effect{spec.Inject{Text: spec.S("replay gate: clean.")}},
			},
			{ // replay failed -> refuse the stop, surface its own output
				On: spec.Stop, To: "loop",
				Guard: &spec.Guard{
					Reads: []string{"cells.replay.term", "cells.replay.wellformed"},
					When: func(c *spec.Context) bool {
						r := c.Cell("replay")
						return r.WellFormed && strings.HasPrefix(r.Term, "fail")
					},
				},
				Do: []spec.Effect{spec.Block{Reason: func(c *spec.Context) string { return c.Cell("replay").Term }}},
			},
			{ // exec output fell outside the language -> fail safe, release
				On: spec.Stop, To: "done",
				Guard: &spec.Guard{
					Reads: []string{"cells.replay.wellformed"},
					When:  func(c *spec.Context) bool { return !c.Cell("replay").WellFormed },
				},
				Do: []spec.Effect{spec.Inject{Text: spec.S("(replay gate inconclusive; releasing.)")}},
			},
		},
	}
	done := spec.State{Name: "done", Terminal: true}

	return spec.Machine{
		Name: "replay-gate",
		Fuel: 6,
		Contract: "You installed replay-gate. `make replay` gates Stop: a nonzero exit " +
			"blocks with its own output; you may not stop while it is red.",
		Initial: "loop",
		States:  []spec.State{loop, done},
		Cells:   []spec.Cell{replay},
	}
}

// Scenarios mirror reviewloop's three-scenario shape for consistency:
// converges, fails safe on unparseable exec output, and stays total under a
// gate that never turns green. sim never shells out — Scenario.Script stubs
// the raw ExecModel-encoded string directly, exactly as it stubs an LLM
// completion for reviewloop's assess cell.
func Scenarios() []sim.Scenario {
	stop := func(n int) []map[string]any {
		evs := make([]map[string]any, n)
		for i := range evs {
			evs[i] = sim.Ev(spec.Stop)
		}
		return evs
	}
	return []sim.Scenario{
		{
			Name:   "converges once replay passes",
			Events: stop(2),
			Script: map[string][]string{"replay": {"1\nFAIL: TestFoo", "0\n"}},
		},
		{
			Name:   "fail-safe on unparseable exec output",
			Events: stop(1),
			Script: map[string][]string{"replay": {"garbage, no newline"}},
		},
		{
			Name:   "total under a stuck failing gate (fuel bound)",
			Events: stop(7),
			Script: map[string][]string{"replay": {"1\nFAIL: TestFoo"}},
		},
	}
}
