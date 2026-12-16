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

// vibeEvents maps Mistral Vibe's hook types (hooks.toml `type`, and the
// payload's hook_event_name) onto the canonical list. post_agent is Stop or
// SubagentStop by parent_session_id, so it is decoded apart from this table.
// notification and session_end have no canonical event and decode as errors.
var vibeEvents = map[string]spec.Trigger{
	"session_start": spec.SessionStart,
	"pre_agent":     spec.UserPromptSubmit,
	"pre_tool":      spec.PreToolUse,
	"post_tool":     spec.PostToolUse,
	"pre_llm":       ModelCallPre,
	"post_llm":      ModelCallPost,
}

// VibeEvent returns the hooks.toml type for a canonical trigger, and false
// when Vibe has no such event.
func VibeEvent(t spec.Trigger) (string, bool) {
	if t == spec.Stop || t == spec.SubagentStop {
		return "post_agent", true
	}
	for native, canon := range vibeEvents {
		if canon == t {
			return native, true
		}
	}
	return "", false
}

// VibeBlocks reports whether a decision "deny" on this trigger does what a
// Block means: refuse the tool call or the prompt, end the turn before the
// model call, or send the agent back with the reason (Stop, post_llm). A deny
// on post_tool replaces the tool output instead, so it is left out.
func VibeBlocks(t spec.Trigger) bool {
	switch t {
	case spec.PreToolUse, spec.UserPromptSubmit, spec.Stop, spec.SubagentStop, ModelCallPre, ModelCallPost:
		return true
	}
	return false
}

// VibeInjects reports whether hook_specific_output.additional_context on this
// trigger reaches the model. Vibe reads it on these three only.
func VibeInjects(t spec.Trigger) bool {
	return t == spec.SessionStart || t == spec.UserPromptSubmit || t == spec.PostToolUse
}

// vibeTools maps Vibe's qualified tool names onto Claude's. Vibe's builtin
// arguments already use Claude's field names (file_path, content, old_string,
// new_string, command), so only the name changes. process.start runs a shell
// command in the background and maps onto Bash so a command guard has no side
// door. Only names seen in a live capture belong here (testdata/vibe/).
var vibeTools = map[string]string{
	"file_system.write_file": "Write",
	"file_system.read_file":  "Read",
	"file_system.edit":       "Edit",
	"file_system.bash":       "Bash",
	"process.start":          "Bash",
}

// VibeMapped returns the Claude tool names Vibe calls are mapped onto.
func VibeMapped() []string {
	var tools []string
	for _, n := range vibeTools {
		tools = append(tools, n)
	}
	sort.Strings(tools)
	return slices.Compact(tools)
}

// decodeVibe maps a Vibe hook payload onto the canonical event. Vibe's field
// names are Claude's already, so most fields copy across. Its transcript_path
// names a session folder of journal chunks, not a file, so a cell or guard
// that reads the transcript sees nothing there and fails safe; compile warns.
func decodeVibe(raw map[string]any) (map[string]any, error) {
	native := asString(raw["hook_event_name"])
	trig, ok := vibeEvents[native]
	if native == "post_agent" {
		trig, ok = spec.Stop, true
		if asString(raw["parent_session_id"]) != "" {
			trig = spec.SubagentStop
		}
	}
	if !ok {
		return nil, fmt.Errorf("vibe: unknown hook_event_name %q", native)
	}
	ev := map[string]any{
		"hook_event_name": string(trig),
		"session_id":      asString(raw["session_id"]),
		"transcript_path": asString(raw["transcript_path"]),
		"cwd":             asString(raw["cwd"]),
		"native":          raw,
	}
	if p := asString(raw["prompt"]); p != "" {
		ev["prompt"] = p
	}
	if name := asString(raw["tool_name"]); name != "" {
		if m, ok := vibeTools[name]; ok {
			name = m
		}
		ev["tool_name"] = name
		input := map[string]any{}
		if args, ok := raw["tool_input"].(map[string]any); ok {
			for k, v := range args {
				input[k] = v
			}
		}
		ev["tool_input"] = input
		ev["tool_use_id"] = asString(raw["tool_call_id"])
	}
	if out, ok := raw["tool_output"]; ok {
		ev["tool_response"] = out
	}
	return ev, nil
}

// encodeVibe always exits 0 with either nothing or one JSON object: Vibe reads
// any other stdout, or a non-zero exit, as a failed hook and lets the action
// through. A Block is decision "deny" with the reason; an Inject is
// hook_specific_output.additional_context. Effects Vibe would ignore on this
// event are dropped with a stderr note, which Vibe shows as a diagnostic.
func encodeVibe(trigger spec.Trigger, out Output, stdout, stderr io.Writer) int {
	reply := map[string]any{}
	if out.Block != nil && VibeBlocks(trigger) {
		reply["decision"] = "deny"
		reply["reason"] = *out.Block
	} else if out.Block != nil {
		fmt.Fprintf(stderr, "stull: vibe %s cannot block; dropped: %s\n", trigger, *out.Block)
	}
	text := strings.Join(out.Inject, "\n")
	if text != "" && VibeInjects(trigger) {
		reply["hook_specific_output"] = map[string]any{"additional_context": text}
	} else if text != "" {
		fmt.Fprintf(stderr, "stull: vibe %s cannot inject; dropped %d line(s)\n", trigger, len(out.Inject))
	}
	if len(reply) > 0 {
		b, _ := json.Marshal(reply)
		fmt.Fprintln(stdout, string(b))
	}
	return 0
}
