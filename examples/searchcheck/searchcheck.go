// Package searchcheck is a worked standing guard on the empty-search footgun:
// the most repeated agent error on this host is claiming a file or mechanism
// does not exist from one empty rg/grep/find/ls result. It nudges rather than
// blocks — PostToolUse cannot gate (see spec.Gating), only inject — so a
// matching empty search gets one line of context, not a stop.
package searchcheck

import (
	"regexp"

	"github.com/justinstimatze/stull/sim"
	"github.com/justinstimatze/stull/spec"
)

// searchCmd matches the search tools this nudge covers. Deliberately narrow —
// widen it if another tool joins the same failure mode.
var searchCmd = regexp.MustCompile(`(?i)\b(rg|grep|fdfind|find|ls)\b`)

// Machine builds the standing guard. One state, one self-looping transition: on
// PostToolUse, if a search command came back with nothing (see
// spec.ToolResponseEmpty), inject a one-line reminder.
func Machine() spec.Machine {
	watch := spec.State{
		Name: "watch",
		On: []spec.Transition{
			{ // empty result from a search command -> nudge, stay watching
				On: spec.PostToolUse, To: "watch",
				Guard: &spec.Guard{
					Reads: []string{"event.tool_name", "event.tool_input.command", "event.tool_response"},
					When:  spec.And(spec.ToolIs("Bash"), spec.CommandMatches(searchCmd), spec.ToolResponseEmpty()),
				},
				Do: []spec.Effect{spec.Inject{Text: spec.S(
					"Empty result. Before concluding this doesn't exist: run `git log --all -- <path>` " +
						"(a stale branch or worktree can hide it), or confirm the binary resolves " +
						"(`command -v <name>`) if this was a command-not-found in disguise.")}},
			},
		},
	}

	return spec.Machine{
		Name: "search-check",
		Fuel: 20, // a nudge budget: only an actual empty-match fires, a real hit or a non-search command is free
		Contract: "You installed search-check. An empty rg/grep/find/ls/fdfind result gets one " +
			"line of context reminding you to check further before concluding absence.",
		Initial: "watch",
		States:  []spec.State{watch}, // no terminal: a standing guard has no natural end (W-HALT, by design)
	}
}

// Scenarios show the nudge firing on a clean empty search, staying free on a
// real hit and on a non-search command, and — the case a naive exit-code
// check would get wrong — NOT firing on a genuine tool error, even though rg
// and fd disagree with each other about what exit code "no matches" gets.
func Scenarios() []sim.Scenario {
	bash := func(cmd, stdout, stderr string, exitCode float64) map[string]any {
		return map[string]any{
			"hook_event_name": "PostToolUse", "session_id": "sim",
			"tool_name": "Bash", "tool_input": map[string]any{"command": cmd},
			"tool_response": map[string]any{"stdout": stdout, "stderr": stderr, "exit_code": exitCode},
		}
	}
	return []sim.Scenario{
		{
			Name: "nudges on a clean empty search, stays free on a hit, a non-search command, or a real error",
			Events: []map[string]any{
				bash("rg TODO src/", "", "", 1),                                   // rg's own no-match exit is 1 -> still a nudge
				bash("rg TODO README.md", "README.md:3:TODO\n", "", 0),            // real hit -> free
				bash("git status", "", "", 0),                                     // not a search -> free
				bash("fdfind pattern.go", "", "", 0),                              // fd's no-match exit is 0 -> nudge
				bash("grep -Z badflag f", "", "grep: invalid option -- 'Z'\n", 2), // errored, not empty -> free
			},
		},
	}
}
