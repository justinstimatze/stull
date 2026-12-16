package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/justinstimatze/stull/spec"
)

func loadVibe(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "vibe", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Every captured Vibe event decodes onto its canonical name and keeps the
// session id the runtime keys state on.
func TestDecodeVibeCaptures(t *testing.T) {
	want := map[string]string{
		"session_start.json":       "SessionStart",
		"pre_agent.json":           "UserPromptSubmit",
		"pre_llm.json":             "ModelCallPre",
		"post_llm.json":            "ModelCallPost",
		"pre_tool-write_file.json": "PreToolUse",
		"post_tool.json":           "PostToolUse",
		"post_agent.json":          "Stop",
	}
	for file, canon := range want {
		raw := loadVibe(t, file)
		ev, err := Vibe.Decode(raw)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if ev["hook_event_name"] != canon {
			t.Errorf("%s: hook_event_name = %v, want %s", file, ev["hook_event_name"], canon)
		}
		if ev["session_id"] == "" || ev["session_id"] != raw["session_id"] {
			t.Errorf("%s: session_id = %v, want %v", file, ev["session_id"], raw["session_id"])
		}
	}
}

func TestDecodeVibePrompt(t *testing.T) {
	ev, err := Vibe.Decode(loadVibe(t, "pre_agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ev["prompt"] == "" || ev["prompt"] == nil {
		t.Error("pre_agent prompt not carried")
	}
}

// Captured builtin calls map onto Claude's tool names with their arguments
// unchanged, since Vibe already uses Claude's field names.
func TestDecodeVibeTools(t *testing.T) {
	cases := map[string]struct{ tool, field string }{
		"pre_tool-write_file.json":    {"Write", "file_path"},
		"pre_tool-read_file.json":     {"Read", "file_path"},
		"pre_tool-edit.json":          {"Edit", "old_string"},
		"pre_tool-bash.json":          {"Bash", "command"},
		"pre_tool-process_start.json": {"Bash", "command"},
	}
	for file, c := range cases {
		ev, err := Vibe.Decode(loadVibe(t, file))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if ev["tool_name"] != c.tool {
			t.Errorf("%s: tool_name = %v, want %s", file, ev["tool_name"], c.tool)
		}
		in, _ := ev["tool_input"].(map[string]any)
		if _, ok := in[c.field]; !ok {
			t.Errorf("%s: tool_input lacks %s: %v", file, c.field, in)
		}
	}
}

func TestDecodeVibeSubagentStop(t *testing.T) {
	raw := loadVibe(t, "post_agent.json")
	raw["parent_session_id"] = "parent"
	ev, err := Vibe.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ev["hook_event_name"] != string(spec.SubagentStop) {
		t.Errorf("post_agent in a subagent = %v, want SubagentStop", ev["hook_event_name"])
	}
}

func TestDecodeVibeUnknownEvent(t *testing.T) {
	if _, err := Vibe.Decode(loadVibe(t, "session_end.json")); err == nil {
		t.Error("session_end has no canonical event and should not decode")
	}
	if _, err := Vibe.Decode(map[string]any{}); err == nil {
		t.Error("an empty payload decoded")
	}
}

func TestEncodeVibe(t *testing.T) {
	reason := "no writes"
	cases := []struct {
		name    string
		trig    spec.Trigger
		out     Output
		stdout  string
		stderrs bool
	}{
		{"deny on PreToolUse", spec.PreToolUse, Output{Block: &reason}, `{"decision":"deny","reason":"no writes"}` + "\n", false},
		{"deny on Stop", spec.Stop, Output{Block: &reason}, `{"decision":"deny","reason":"no writes"}` + "\n", false},
		{"deny on UserPromptSubmit", spec.UserPromptSubmit, Output{Block: &reason}, `{"decision":"deny","reason":"no writes"}` + "\n", false},
		{"noop is silent", spec.PreToolUse, Output{}, "", false},
		{"block where it cannot", spec.PostToolUse, Output{Block: &reason}, "", true},
		{"inject on SessionStart", spec.SessionStart, Output{Inject: []string{"a", "b"}}, `{"hook_specific_output":{"additional_context":"a\nb"}}` + "\n", false},
		{"inject where it cannot", spec.Stop, Output{Inject: []string{"x"}}, "", true},
		{"budget halt is loud", spec.PreToolUse, Output{BudgetHalt: true}, "", true},
	}
	for _, c := range cases {
		stdout, stderr, code := encode(Vibe, c.trig, c.out)
		if code != 0 {
			t.Errorf("%s: exit %d; Vibe replies must exit 0", c.name, code)
		}
		if stdout != c.stdout {
			t.Errorf("%s: stdout %q, want %q", c.name, stdout, c.stdout)
		}
		if (stderr != "") != c.stderrs {
			t.Errorf("%s: stderr %q", c.name, stderr)
		}
	}
}

// A guard written against Claude's tool names denies the captured Vibe write,
// end to end through Decode, Dispatch and Encode.
func TestVibeDenyEndToEnd(t *testing.T) {
	m := spec.Machine{
		Name: "deny-write", Fuel: 5, Initial: "watch",
		States: []spec.State{{Name: "watch", On: []spec.Transition{{
			On: spec.PreToolUse, To: "watch",
			Guard: &spec.Guard{Reads: []string{"event.tool_name"}, When: spec.ToolIs("Write")},
			Do:    []spec.Effect{spec.Block{Reason: spec.S("writes are blocked")}},
		}}}},
	}
	ev, err := Vibe.Decode(loadVibe(t, "pre_tool-write_file.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := &spec.Context{Event: ev, State: m.Initial, Fuel: m.Fuel, Vars: map[string]any{}, Cells: map[string]*spec.CellResult{}}
	out := SafeDispatch(m, ev, ctx, nil)
	stdout, _, code := encode(Vibe, spec.PreToolUse, out)
	if code != 0 || stdout != `{"decision":"deny","reason":"writes are blocked"}`+"\n" {
		t.Errorf("exit %d stdout %q", code, stdout)
	}
}
