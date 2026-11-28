package compile_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/justinstimatze/stull/compile"
	"github.com/justinstimatze/stull/spec"
)

// sound is a minimal compilable machine using the given triggers out of its
// initial state (each to a terminal, so it passes check).
func sound(name string, triggers ...spec.Trigger) spec.Machine {
	var ts []spec.Transition
	for _, t := range triggers {
		ts = append(ts, spec.Transition{On: t, To: "done"})
	}
	return spec.Machine{
		Name: name, Fuel: 2, Initial: "a",
		States: []spec.State{
			{Name: "a", On: ts},
			{Name: "done", Terminal: true},
		},
	}
}

func TestFragmentEmitsExactlyTheUsedTriggers(t *testing.T) {
	m := sound("two", spec.Stop, spec.UserPromptSubmit)
	frag, err := compile.SettingsFragment(m, "stull")
	if err != nil {
		t.Fatalf("sound machine should compile: %v", err)
	}
	hooks, ok := frag["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("fragment missing hooks block: %v", frag)
	}
	if len(hooks) != 2 || hooks["Stop"] == nil || hooks["UserPromptSubmit"] == nil {
		t.Fatalf("want exactly Stop+UserPromptSubmit hooks, got keys %v", keys(hooks))
	}
	// A trigger the machine does not use must not appear.
	if _, leaked := hooks["PreToolUse"]; leaked {
		t.Fatalf("emitted a hook for an unused trigger: %v", keys(hooks))
	}
}

func TestOnlyUsedTrigger(t *testing.T) {
	m := sound("one", spec.PreToolUse)
	frag, _ := compile.SettingsFragment(m, "stull")
	hooks := frag["hooks"].(map[string]any)
	if len(hooks) != 1 || hooks["PreToolUse"] == nil {
		t.Fatalf("want exactly one PreToolUse hook, got %v", keys(hooks))
	}
}

func TestUnsoundMachineDoesNotCompile(t *testing.T) {
	m := sound("bad", spec.Stop)
	m.Fuel = 0 // E-FUEL: no positive step budget
	if _, err := compile.SettingsFragment(m, "stull"); err == nil {
		t.Fatal("a machine that fails check must not compile to hooks")
	}
}

func TestJSONShapeAndBinaryWiring(t *testing.T) {
	m := sound("wire", spec.Stop)
	out, err := compile.SettingsJSON(m, "/usr/local/bin/stull")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(out)) {
		t.Fatalf("output is not valid JSON:\n%s", out)
	}
	// The emitted command must invoke the named binary on this machine.
	if !strings.Contains(out, "/usr/local/bin/stull run --machine wire") {
		t.Fatalf("command not wired to the binary+machine:\n%s", out)
	}
	if !strings.Contains(out, `"type": "command"`) {
		t.Fatalf("hook is not a command hook:\n%s", out)
	}
}

// The two entry shapes are the ones agy loaded and fired live: a flat
// {type, command, timeout} list for lifecycle events, {matcher, hooks} for
// tool events. Swapping them makes agy reject the file or skip the hook.
func TestAntigravityShape(t *testing.T) {
	m := sound("ag", spec.PreToolUse, spec.Stop)
	doc, warns, err := compile.AntigravityHooks(m, "/bin/stull")
	if err != nil || len(warns) != 0 {
		t.Fatalf("err %v warns %v", err, warns)
	}
	events, ok := doc["stull-ag"].(map[string]any)
	if !ok || len(doc) != 1 {
		t.Fatalf("want one namespaced key stull-ag, got %v", doc)
	}
	if len(events) != 2 {
		t.Fatalf("want PreToolUse and Stop, got %v", keys(events))
	}
	want := map[string]any{"type": "command", "command": "/bin/stull run --machine ag --target antigravity", "timeout": 60}
	stop := events["Stop"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(stop, want) {
		t.Errorf("Stop entry = %v, want flat %v", stop, want)
	}
	pre := events["PreToolUse"].([]any)[0].(map[string]any)
	if pre["matcher"] != ".*" || !reflect.DeepEqual(pre["hooks"], []any{want}) {
		t.Errorf("PreToolUse entry = %v, want {matcher, hooks:[%v]}", pre, want)
	}
}

func TestAntigravityRefusesAbsentEvent(t *testing.T) {
	m := sound("ups", spec.UserPromptSubmit)
	if _, _, err := compile.AntigravityHooks(m, "stull"); err == nil || !strings.Contains(err.Error(), "UserPromptSubmit") {
		t.Fatalf("want an error naming UserPromptSubmit, got %v", err)
	}
}

func TestAntigravityWarnsOnDroppedEffects(t *testing.T) {
	m := sound("drop", spec.Stop)
	m.States[0].On[0].Do = []spec.Effect{spec.Block{Reason: spec.S("no")}}
	_, warns, err := compile.AntigravityHooks(m, "stull")
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "only block PreToolUse") {
		t.Fatalf("want one dropped-Block warning, got %v", warns)
	}
}

// A Grep guard compiles for Antigravity, where no tool maps onto Grep, so it
// must warn instead of passing clean.
func TestAntigravityWarnsOnUnmappedToolGuard(t *testing.T) {
	m := sound("grep", spec.PreToolUse)
	m.States[0].On[0].Guard = &spec.Guard{
		Reads: []string{"event.tool_name", "event.tool_input.pattern"},
		When:  spec.ToolIs("Grep"),
	}
	_, warns, err := compile.AntigravityHooks(m, "stull")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warns, "\n")
	if len(warns) != 2 || !strings.Contains(joined, "maps only Bash, Write") || !strings.Contains(joined, "tool_input.pattern") {
		t.Fatalf("want a tool_name warning and a tool_input.pattern warning, got %v", warns)
	}
	m.States[0].On[0].Guard.Reads = []string{"event.tool_input.file_path"}
	if _, warns, _ := compile.AntigravityHooks(m, "stull"); len(warns) != 0 {
		t.Fatalf("file_path is mapped; want no warning, got %v", warns)
	}
	// command is mapped from run_command, but send_input into a live shell is
	// not, so a command guard still warns, once, naming the side door.
	m.States[0].On[0].Guard.Reads = []string{"event.tool_input.command"}
	if _, warns, _ := compile.AntigravityHooks(m, "stull"); len(warns) != 1 || !strings.Contains(warns[0], "send_input") {
		t.Fatalf("want one send_input warning, got %v", warns)
	}
}

func keys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}
