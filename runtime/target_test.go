package runtime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/justinstimatze/stull/spec"
)

func loadAntigravity(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "antigravity", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParseTarget(t *testing.T) {
	for in, want := range map[string]Target{"": Claude, "claude": Claude, "antigravity": Antigravity, "vibe": Vibe} {
		if got, ok := ParseTarget(in); !ok || got != want {
			t.Errorf("ParseTarget(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := ParseTarget("codex"); ok {
		t.Error("ParseTarget(codex) accepted a target with no adapter")
	}
}

// Every captured Antigravity event decodes onto its canonical name and keeps
// the session id the runtime keys state on.
func TestDecodeAntigravityCaptures(t *testing.T) {
	want := map[string]string{
		"SessionStart.json":   "SessionStart",
		"PreInvocation.json":  "ModelCallPre",
		"PostInvocation.json": "ModelCallPost",
		"PreToolUse.json":     "PreToolUse",
		"PostToolUse.json":    "PostToolUse",
		"Stop.json":           "Stop",
	}
	for file, canon := range want {
		raw := loadAntigravity(t, file)
		ev, err := Antigravity.Decode(raw)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if ev["hook_event_name"] != canon {
			t.Errorf("%s: hook_event_name = %v, want %s", file, ev["hook_event_name"], canon)
		}
		if ev["session_id"] == "" || ev["session_id"] != raw["conversationId"] {
			t.Errorf("%s: session_id = %v, want conversationId %v", file, ev["session_id"], raw["conversationId"])
		}
		if ev["transcript_path"] != raw["transcriptPath"] {
			t.Errorf("%s: transcript_path not carried", file)
		}
	}
}

func TestDecodeAntigravityToolCall(t *testing.T) {
	ev, err := Antigravity.Decode(loadAntigravity(t, "PreToolUse.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ev["tool_name"] != "Write" {
		t.Errorf("tool_name = %v, want Write (mapped from write_file)", ev["tool_name"])
	}
	in, _ := ev["tool_input"].(map[string]any)
	if in["file_path"] != "/work/project/hello.txt" || in["content"] != "hookprobe" {
		t.Errorf("tool_input = %v, want file_path and content mapped from Path and Content", in)
	}
	if ev["tool_use_id"] == "" {
		t.Error("tool_use_id missing")
	}
	if _, ok := ev["native"].(map[string]any); !ok {
		t.Error("native payload not kept")
	}
}

// A Claude Bash guard (deny-add-all's shape) matches the captured run_command.
func TestDecodeAntigravityRunCommand(t *testing.T) {
	ev, err := Antigravity.Decode(loadAntigravity(t, "PreToolUse-run_command.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := &spec.Context{Event: ev}
	if !spec.And(spec.ToolIs("Bash"), spec.CommandMatches(regexp.MustCompile(`^echo hookprobe`)))(ctx) {
		t.Errorf("Bash guard missed run_command: tool_name %v tool_input %v", ev["tool_name"], ev["tool_input"])
	}
}

// Each captured file tool lands on Claude's name and field names.
func TestDecodeAntigravityFileTools(t *testing.T) {
	for file, want := range map[string]struct {
		tool   string
		fields []string
	}{
		"PreToolUse-read_file.json": {"Read", []string{"file_path"}},
		"PreToolUse-edit_file.json": {"Edit", []string{"file_path", "old_string", "new_string"}},
	} {
		ev, err := Antigravity.Decode(loadAntigravity(t, file))
		if err != nil {
			t.Fatal(err)
		}
		if ev["tool_name"] != want.tool {
			t.Errorf("%s: tool_name %v, want %s", file, ev["tool_name"], want.tool)
		}
		in, _ := ev["tool_input"].(map[string]any)
		for _, f := range want.fields {
			if s, _ := in[f].(string); s == "" {
				t.Errorf("%s: tool_input.%s empty in %v", file, f, in)
			}
		}
	}
}

// Input typed into a running process (manage_task send_input) reaches a Bash
// guard as a command; other manage_task actions keep their native name.
func TestDecodeAntigravitySendInput(t *testing.T) {
	raw := loadAntigravity(t, "PreToolUse-send_input.json")
	ev, err := Antigravity.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.And(spec.ToolIs("Bash"), spec.CommandMatches(regexp.MustCompile(`^hookprobe`)))(&spec.Context{Event: ev}) {
		t.Errorf("Bash guard missed send_input: tool_name %v tool_input %v", ev["tool_name"], ev["tool_input"])
	}
	raw["toolCall"].(map[string]any)["args"].(map[string]any)["Action"] = "kill"
	if ev, _ := Antigravity.Decode(raw); ev["tool_name"] != "manage_task" {
		t.Errorf("manage_task kill mapped to %v; only send_input carries a command", ev["tool_name"])
	}
}

func TestDecodeAntigravityUnknownTool(t *testing.T) {
	raw := loadAntigravity(t, "PreToolUse.json")
	raw["toolCall"] = map[string]any{"name": "manage_task", "args": map[string]any{"Op": "x"}, "id": "c1"}
	ev, err := Antigravity.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ev["tool_name"] != "manage_task" {
		t.Errorf("unmapped tool renamed to %v; must pass through native", ev["tool_name"])
	}
}

func TestDecodeAntigravityUnknownEvent(t *testing.T) {
	if _, err := Antigravity.Decode(map[string]any{"hookEventName": "Nope"}); err == nil {
		t.Error("unknown event decoded; want an error so the caller fails open")
	}
	if _, err := Antigravity.Decode(map[string]any{}); err == nil {
		t.Error("payload without hookEventName decoded")
	}
}

func encode(t Target, trig spec.Trigger, out Output) (string, string, int) {
	var o, e bytes.Buffer
	code := t.Encode(trig, out, &o, &e)
	return o.String(), e.String(), code
}

func TestEncodeAntigravity(t *testing.T) {
	reason := "no writes"
	cases := []struct {
		name    string
		trig    spec.Trigger
		out     Output
		stdout  string
		stderrs bool
	}{
		{"deny on PreToolUse", spec.PreToolUse, Output{Block: &reason}, `{"decision":"deny","reason":"no writes"}` + "\n", false},
		// A PreToolUse reply of {} is a deny on Antigravity (seen live), so a
		// no-op must be an empty stdout.
		{"noop is silent", spec.PreToolUse, Output{}, "", false},
		{"block where it cannot", spec.PostToolUse, Output{Block: &reason}, "", true},
		{"inject on SessionStart", spec.SessionStart, Output{Inject: []string{"a", "b"}}, `{"injectSteps":[{"systemMessage":{"systemMessage":"a\nb"}}]}` + "\n", false},
		{"inject on PreInvocation", ModelCallPre, Output{Inject: []string{"x"}}, `{"injectSteps":[{"systemMessage":{"systemMessage":"x"}}]}` + "\n", false},
		{"inject where it cannot", spec.Stop, Output{Inject: []string{"x"}}, "", true},
		{"empty inject is silent", spec.SessionStart, Output{Inject: []string{""}}, "", false},
		{"budget halt is loud", spec.PreToolUse, Output{BudgetHalt: true}, "", true},
	}
	for _, c := range cases {
		stdout, stderr, code := encode(Antigravity, c.trig, c.out)
		if code != 0 {
			t.Errorf("%s: exit %d; Antigravity replies must exit 0", c.name, code)
		}
		if stdout != c.stdout {
			t.Errorf("%s: stdout %q, want %q", c.name, stdout, c.stdout)
		}
		if (stderr != "") != c.stderrs {
			t.Errorf("%s: stderr %q", c.name, stderr)
		}
	}
}

// The Claude encoding is the one Emit always had: exit 2 plus the reason on
// stderr to block, additionalContext JSON to inject.
func TestEncodeClaudeUnchanged(t *testing.T) {
	reason := "stop"
	if _, stderr, code := encode(Claude, spec.PreToolUse, Output{Block: &reason}); code != 2 || stderr != "stop\n" {
		t.Errorf("claude block: exit %d stderr %q", code, stderr)
	}
	stdout, _, code := encode(Claude, spec.SessionStart, Output{Inject: []string{"a", "b"}})
	if code != 0 || stdout != `{"hookSpecificOutput":{"additionalContext":"a\nb","hookEventName":"SessionStart"}}`+"\n" {
		t.Errorf("claude inject: exit %d stdout %q", code, stdout)
	}
}

// A guard written against Claude's tool names denies the captured Antigravity
// write, end to end through Decode, Dispatch and Encode.
func TestAntigravityDenyEndToEnd(t *testing.T) {
	m := spec.Machine{
		Name: "deny-write", Fuel: 5, Initial: "watch",
		States: []spec.State{{Name: "watch", On: []spec.Transition{{
			On: spec.PreToolUse, To: "watch",
			Guard: &spec.Guard{Reads: []string{"event.tool_name"}, When: spec.ToolIs("Write")},
			Do:    []spec.Effect{spec.Block{Reason: spec.S("writes are blocked")}},
		}}}},
	}
	ev, err := Antigravity.Decode(loadAntigravity(t, "PreToolUse.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := &spec.Context{Event: ev, State: m.Initial, Fuel: m.Fuel, Vars: map[string]any{}, Cells: map[string]*spec.CellResult{}}
	out := SafeDispatch(m, ev, ctx, nil)
	stdout, _, code := encode(Antigravity, spec.PreToolUse, out)
	if code != 0 || stdout != `{"decision":"deny","reason":"writes are blocked"}`+"\n" {
		t.Errorf("exit %d stdout %q", code, stdout)
	}
}
