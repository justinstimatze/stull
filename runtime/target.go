package runtime

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/justinstimatze/stull/spec"
)

// Target names the harness a hook runs under. The dispatcher works on one
// canonical event shape (Claude Code's); a Target's Decode maps the harness's
// stdin payload onto it and its Encode maps an Output back onto the harness's
// reply. Both are pure, so they are golden-tested against captured payloads
// (testdata/<target>/), never against hand-written ones.
type Target string

const (
	Claude      Target = "claude"
	Antigravity Target = "antigravity"
	Vibe        Target = "vibe"
)

// ParseTarget accepts a --target value. The empty string is Claude, so every
// hook compiled before targets existed keeps its meaning.
func ParseTarget(s string) (Target, bool) {
	switch Target(s) {
	case "", Claude:
		return Claude, true
	case Antigravity:
		return Antigravity, true
	case Vibe:
		return Vibe, true
	}
	return "", false
}

// Canonical events with no Claude Code counterpart (SPEC.md law 8).
const (
	ModelCallPre  spec.Trigger = "ModelCallPre"
	ModelCallPost spec.Trigger = "ModelCallPost"
)

// antigravityEvents maps Antigravity's hookEventName onto the canonical list.
var antigravityEvents = map[string]spec.Trigger{
	"SessionStart":   spec.SessionStart,
	"PreToolUse":     spec.PreToolUse,
	"PostToolUse":    spec.PostToolUse,
	"Stop":           spec.Stop,
	"PreInvocation":  ModelCallPre,
	"PostInvocation": ModelCallPost,
}

// AntigravityEvent returns the Antigravity hookEventName for a canonical
// trigger, and false when Antigravity has no such event (UserPromptSubmit,
// Notification, ...). compile uses it so the two directions share one table.
func AntigravityEvent(t spec.Trigger) (string, bool) {
	for native, canon := range antigravityEvents {
		if canon == t {
			return native, true
		}
	}
	return "", false
}

// AntigravityInjects reports whether an inject on this canonical trigger
// reaches the model on Antigravity (seen live for these two only).
func AntigravityInjects(t spec.Trigger) bool {
	return t == spec.SessionStart || t == ModelCallPre
}

// AntigravityToolEvent reports whether an Antigravity event takes the
// {matcher, hooks} entry shape. The lifecycle events take a flat list, and the
// wrong shape either rejects the whole file or loads and never fires.
func AntigravityToolEvent(native string) bool {
	return native == "PreToolUse" || native == "PostToolUse"
}

// AntigravityMapped returns the Claude tool names Antigravity calls are mapped
// onto, and the Claude tool_input fields those mappings produce. compile warns
// on a guard that reads anything outside them.
func AntigravityMapped() (tools []string, fields map[string]bool) {
	fields = map[string]bool{}
	for _, m := range antigravityTools {
		tools = append(tools, m.name)
		for _, f := range m.args {
			fields[f] = true
		}
	}
	sort.Strings(tools)
	return slices.Compact(tools), fields
}

// antigravityTools maps Antigravity tool names, and their PascalCase args, onto
// Claude's, so a guard written as ToolIs("Write") holds on both harnesses. Only
// names seen in a live capture belong here; a tool missing from the table
// passes through under its native name, which a Claude-named guard never
// matches (it fails toward not blocking, which is the documented posture).
var antigravityTools = map[string]struct {
	name string
	args map[string]string
}{
	"write_file":  {"Write", map[string]string{"Path": "file_path", "Content": "content"}},
	"read_file":   {"Read", map[string]string{"Path": "file_path"}},
	"edit_file":   {"Edit", map[string]string{"Path": "file_path", "Target": "old_string", "Replacement": "new_string"}},
	"run_command": {"Bash", map[string]string{"CommandLine": "command"}},
	// Text typed into a running process (a shell started by run_command) is
	// manage_task with Action send_input, keyed here as "tool:Action". It maps
	// onto Bash so a command guard has no side door; the cost is that input to
	// a non-shell process is checked as a command too.
	"manage_task:send_input": {"Bash", map[string]string{"Input": "command"}},
}

// Decode maps one harness payload onto the canonical event. The original
// payload is kept under "native" for guards that need a field with no
// canonical name. An unknown target or event is an error; the caller fails
// open on it.
func (t Target) Decode(raw map[string]any) (map[string]any, error) {
	switch t {
	case Claude:
		return raw, nil
	case Antigravity:
		return decodeAntigravity(raw)
	case Vibe:
		return decodeVibe(raw)
	}
	return nil, fmt.Errorf("unknown target %q", t)
}

func decodeAntigravity(raw map[string]any) (map[string]any, error) {
	trig, ok := antigravityEvents[asString(raw["hookEventName"])]
	if !ok {
		return nil, fmt.Errorf("antigravity: unknown hookEventName %q", asString(raw["hookEventName"]))
	}
	ev := map[string]any{
		"hook_event_name": string(trig),
		"session_id":      asString(raw["conversationId"]),
		"transcript_path": asString(raw["transcriptPath"]),
		"cwd":             asString(raw["cwd"]),
		"native":          raw,
	}
	if p := asString(raw["lastUserInput"]); p != "" {
		ev["prompt"] = p // observe-only: Antigravity has no UserPromptSubmit to gate
	}
	if tc, ok := raw["toolCall"].(map[string]any); ok {
		name := asString(tc["name"])
		args, _ := tc["args"].(map[string]any)
		input := map[string]any{}
		key := name
		if a, ok := args["Action"].(string); ok && name == "manage_task" {
			key = name + ":" + a
		}
		if m, ok := antigravityTools[key]; ok {
			name = m.name
			for k, v := range args {
				if ck, ok := m.args[k]; ok {
					k = ck
				}
				input[k] = v
			}
		} else {
			for k, v := range args {
				input[k] = v
			}
		}
		ev["tool_name"] = name
		ev["tool_input"] = input
		ev["tool_use_id"] = asString(tc["id"])
	}
	return ev, nil
}

// Encode renders out as this target's hook reply and returns the exit code.
func (t Target) Encode(trigger spec.Trigger, out Output, stdout, stderr io.Writer) int {
	if out.BudgetHalt {
		fmt.Fprintln(stderr, "stull: step budget exhausted — machine is no longer gating; if this is a standing guard it has STOPPED guarding this session.")
	}
	switch t {
	case Antigravity:
		return encodeAntigravity(trigger, out, stdout, stderr)
	case Vibe:
		return encodeVibe(trigger, out, stdout, stderr)
	default:
		return encodeClaude(trigger, out, stdout, stderr)
	}
}

func encodeClaude(trigger spec.Trigger, out Output, stdout, stderr io.Writer) int {
	if out.Block != nil && spec.Gating(trigger) {
		fmt.Fprintln(stderr, *out.Block)
		return 2
	}
	if len(out.Inject) > 0 {
		payload := map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName":     string(trigger),
			"additionalContext": strings.Join(out.Inject, "\n"),
		}}
		b, _ := json.Marshal(payload)
		fmt.Fprintln(stdout, string(b))
	}
	return 0
}

// encodeAntigravity always exits 0: Antigravity reads a non-zero exit as a
// failed hook, and a refusal travels in the JSON body instead. A PreToolUse
// deny is verified live (the call is skipped and the model sees the reason).
// With no decision it writes nothing: live, an empty stdout lets the call
// through, while a PreToolUse reply of `{}` is read as a deny with an empty
// reason. Silence is also what every fail-open path produces, so the two agree.
// Inject is an injectSteps systemMessage, the shape agy's embedded hook docs
// give; on SessionStart and PreInvocation the model was seen to receive it.
// Other events drop it with a stderr note rather than send it untested.
func encodeAntigravity(trigger spec.Trigger, out Output, stdout, stderr io.Writer) int {
	reply := map[string]any{}
	if out.Block != nil && trigger == spec.PreToolUse {
		reply["decision"] = "deny"
		reply["reason"] = *out.Block
	} else if out.Block != nil {
		fmt.Fprintf(stderr, "stull: antigravity %s cannot block; dropped: %s\n", trigger, *out.Block)
	}
	text := strings.Join(out.Inject, "\n")
	if text != "" && AntigravityInjects(trigger) {
		// An empty systemMessage is skipped: it would add a blank step to the
		// conversation for nothing.
		reply["injectSteps"] = []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}}
	} else if text != "" {
		fmt.Fprintf(stderr, "stull: antigravity %s cannot inject; dropped %d line(s)\n", trigger, len(out.Inject))
	}
	if len(reply) > 0 {
		b, _ := json.Marshal(reply)
		fmt.Fprintln(stdout, string(b))
	}
	return 0
}
