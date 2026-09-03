// Package sim runs a machine deterministically against a scripted oracle, so the
// whole control-flow skeleton can be proven out without a model call. It is the
// empirical complement to package check: check proves the shape is sound; sim
// shows a sound machine actually steps, branches, halts, and stays total.
package sim

import (
	"fmt"
	"strings"

	"github.com/justinstimatze/stull/runtime"
	"github.com/justinstimatze/stull/spec"
)

// Scenario scripts a run: a list of hook events and, per cell, the sequence of
// raw completions the scripted Model should return (the last value repeats if
// events outrun the script).
type Scenario struct {
	Name   string
	Events []map[string]any
	Script map[string][]string
}

// Ev is a convenience constructor for a hook event of the given trigger.
func Ev(t spec.Trigger) map[string]any {
	return map[string]any{"hook_event_name": string(t), "session_id": "sim"}
}

// Stops builds n Stop events — the event list every cell-gated Stop-loop
// scenario needs, regardless of what its oracle is.
func Stops(n int) []map[string]any {
	evs := make([]map[string]any, n)
	for i := range evs {
		evs[i] = Ev(spec.Stop)
	}
	return evs
}

// StopLoopSpec configures the three canonical Stop-loop demo scenarios shared
// by every cell-gated Stop machine in this repo (reviewloop, replaygate):
// converges, fails safe on a malformed cell answer, and stays total under an
// oracle that never resolves.
type StopLoopSpec struct {
	Cell string // the gated cell's name

	// Pending are scripted answers repeated while the loop should keep
	// blocking, in order. The converge scenario scripts these then Done; the
	// stuck scenario repeats Pending[0] for Fuel+1 events — exactly enough to
	// observe the fuel-exhausted halt.
	Pending   []string
	Done      string // the answer that lets the loop converge
	Malformed string // any answer outside the cell's language
	Fuel      int    // the machine's own Fuel bound

	// Names overrides the three default scenario names, in declaration order
	// [converges, fail-safe, stuck]. A zero value keeps that slot's default —
	// scenario names are documentation as much as test data, so a machine
	// with its own flavor of "converges" isn't stuck with a generic one.
	Names [3]string
}

// StopLoopScenarios builds the three scenarios StopLoopSpec describes.
func StopLoopScenarios(s StopLoopSpec) []Scenario {
	names := [3]string{
		"converges",
		"fail-safe (output outside the language)",
		"total under a stuck oracle (fuel bound)",
	}
	for i, n := range s.Names {
		if n != "" {
			names[i] = n
		}
	}
	converge := append(append([]string{}, s.Pending...), s.Done)
	return []Scenario{
		{
			Name:   names[0],
			Events: Stops(len(converge)),
			Script: map[string][]string{s.Cell: converge},
		},
		{
			Name:   names[1],
			Events: Stops(1),
			Script: map[string][]string{s.Cell: {s.Malformed}},
		},
		{
			Name:   names[2],
			Events: Stops(s.Fuel + 1),
			Script: map[string][]string{s.Cell: {s.Pending[0]}},
		},
	}
}

// Step records one dispatched event for the trace.
type Step struct {
	Trigger    string
	From, To   string
	FuelBefore int
	FuelAfter  int
	Kind       string
	Detail     string
	Lint       []string // authoring-time warnings raised while dispatching this event
}

// Run executes the scenario and returns the trace plus the final context.
func Run(m spec.Machine, sc Scenario) ([]Step, *spec.Context) {
	counters := map[string]int{}
	model := func(c spec.Cell, _ *spec.Context) string {
		seq := sc.Script[c.Name]
		i := counters[c.Name]
		counters[c.Name]++
		if len(seq) == 0 {
			return ""
		}
		if i >= len(seq) {
			i = len(seq) - 1
		}
		return seq[i]
	}

	ctx := &spec.Context{State: m.Initial, Fuel: m.Fuel,
		Vars: map[string]any{}, Cells: map[string]*spec.CellResult{}}
	var steps []Step
	for _, ev := range sc.Events {
		ctx.Event = ev
		// A real runtime loads the transcript tail from transcript_path; a sim has
		// no file, so a scenario supplies the assistant text inline as ev["transcript"]
		// for deterministic transcript guards (TranscriptMatches) to match against.
		ctx.Transcript = asString(ev["transcript"])
		from, fuelBefore := ctx.State, ctx.Fuel
		out := runtime.SafeDispatch(m, ev, ctx, model)
		steps = append(steps, Step{
			Trigger:    asString(ev["hook_event_name"]),
			From:       from,
			To:         ctx.State,
			FuelBefore: fuelBefore,
			FuelAfter:  ctx.Fuel,
			Kind:       out.Kind(),
			Detail:     detail(out),
			Lint:       out.Lint,
		})
	}
	return steps, ctx
}

// Lint returns every authoring-time warning raised across a trace. A non-empty
// result means the machine has a footgun a reader should never ship — `stull
// sim` exits non-zero on it.
func Lint(steps []Step) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Lint...)
	}
	return out
}

// Render formats a trace as a table.
func Render(name string, steps []Step) string {
	var b strings.Builder
	fmt.Fprintf(&b, "scenario %q\n", name)
	fmt.Fprintf(&b, "  %-12s %-8s %-8s %-5s %-7s %s\n", "trigger", "from", "to", "fuel", "kind", "detail")
	for _, s := range steps {
		fmt.Fprintf(&b, "  %-12s %-8s %-8s %d->%-2d %-7s %s\n",
			s.Trigger, s.From, s.To, s.FuelBefore, s.FuelAfter, s.Kind, s.Detail)
		for _, l := range s.Lint {
			fmt.Fprintf(&b, "  ⚠ LINT: %s\n", l)
		}
	}
	return b.String()
}

func detail(o runtime.Output) string {
	switch o.Kind() {
	case "block":
		return "exit2: " + *o.Block
	case "inject":
		s := "ctx: " + strings.Join(o.Inject, " / ")
		if len(o.Vars) > 0 { // an inject that also cleared/updated memory
			s += " · set " + strings.Join(o.Vars, ",")
		}
		return s
	case "setvar":
		return "set " + strings.Join(o.Vars, ",")
	case "budget":
		if len(o.Inject) > 0 {
			return strings.Join(o.Inject, " / ")
		}
		return "released (out of fuel)"
	default:
		return "-"
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
