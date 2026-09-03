package sim_test

import (
	"testing"

	"github.com/justinstimatze/stull/examples/reviewloop"
	"github.com/justinstimatze/stull/sim"
	"github.com/justinstimatze/stull/spec"
)

func kinds(steps []sim.Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.Kind
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestConverges(t *testing.T) {
	m := reviewloop.Machine()
	sc := sim.Scenario{
		Events: []map[string]any{sim.Ev(spec.Stop), sim.Ev(spec.Stop), sim.Ev(spec.Stop)},
		Script: map[string][]string{"assess": {"incomplete", "incomplete", "complete"}},
	}
	steps, ctx := sim.Run(m, sc)
	if want := []string{"block", "block", "inject"}; !eq(kinds(steps), want) {
		t.Fatalf("kinds = %v, want %v", kinds(steps), want)
	}
	if ctx.State != "done" {
		t.Fatalf("final state = %q, want done", ctx.State)
	}
}

func TestFailSafeOnInvalidOracle(t *testing.T) {
	m := reviewloop.Machine()
	sc := sim.Scenario{
		Events: []map[string]any{sim.Ev(spec.Stop)},
		Script: map[string][]string{"assess": {"uhh maybe"}},
	}
	steps, ctx := sim.Run(m, sc)
	if ctx.State != "done" {
		t.Fatalf("invalid oracle output should release to done, got %q", ctx.State)
	}
	if steps[0].Kind != "inject" {
		t.Fatalf("expected an inject (release), got %q", steps[0].Kind)
	}
}

// StopLoopScenarios must reproduce exactly the three properties every
// cell-gated Stop machine in this repo is built to demonstrate — it's shared
// infrastructure now (reviewloop, replaygate), so it earns its own direct
// test instead of only indirect coverage through those two.
func TestStopLoopScenarios(t *testing.T) {
	scs := sim.StopLoopScenarios(sim.StopLoopSpec{
		Cell:      "assess",
		Pending:   []string{"incomplete", "incomplete"},
		Done:      "complete",
		Malformed: "uhh maybe",
		Fuel:      4,
	})
	if len(scs) != 3 {
		t.Fatalf("want 3 scenarios, got %d", len(scs))
	}
	m := reviewloop.Machine()

	steps, ctx := sim.Run(m, scs[0])
	if want := []string{"block", "block", "inject"}; !eq(kinds(steps), want) {
		t.Fatalf("converge kinds = %v, want %v", kinds(steps), want)
	}
	if ctx.State != "done" {
		t.Fatalf("converge final state = %q, want done", ctx.State)
	}

	steps, ctx = sim.Run(m, scs[1])
	if ctx.State != "done" || steps[0].Kind != "inject" {
		t.Fatalf("fail-safe scenario should release to done via inject, got state=%q kind=%s", ctx.State, steps[0].Kind)
	}

	steps, _ = sim.Run(m, scs[2])
	if got := len(steps); got != m.Fuel+1 {
		t.Fatalf("stuck scenario should run Fuel+1 events, got %d events for fuel %d", got, m.Fuel)
	}
	if last := steps[len(steps)-1]; last.Kind == "block" {
		t.Fatalf("a stuck oracle must not block forever; last step kind = %s", last.Kind)
	}
}

func TestTotalUnderStuckOracle(t *testing.T) {
	m := reviewloop.Machine() // fuel 4
	evs := make([]map[string]any, 6)
	for i := range evs {
		evs[i] = sim.Ev(spec.Stop)
	}
	sc := sim.Scenario{Events: evs, Script: map[string][]string{"assess": {"incomplete"}}}
	steps, _ := sim.Run(m, sc)

	// Totality: a stuck oracle can never block more than `fuel` times, and once
	// the budget is spent every further event releases instead of blocking.
	blocks := 0
	budgetReached := false
	for i, s := range steps {
		if s.Kind == "block" {
			blocks++
			if budgetReached {
				t.Fatalf("step %d blocked after the budget was spent; loop is not total", i)
			}
		}
		if s.FuelAfter <= 0 {
			budgetReached = true
		}
	}
	if blocks > m.Fuel {
		t.Fatalf("blocked %d times with fuel %d; bound violated", blocks, m.Fuel)
	}
	if last := steps[len(steps)-1]; last.Kind == "block" {
		t.Fatalf("a stuck oracle must not block forever; last step kind = %s", last.Kind)
	}
}
