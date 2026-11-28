// Package compile turns a sound machine into a Claude Code settings.json hooks
// fragment. The machine is validated first (a machine that does not pass check
// does not compile). The fragment registers the single generic dispatcher once
// per trigger the machine actually uses — definitions are written once and never
// mutated, so there is no /hooks refresh dance; all dynamism flows through the
// per-session state the runtime reads.
package compile

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/justinstimatze/stull/check"
	"github.com/justinstimatze/stull/runtime"
	"github.com/justinstimatze/stull/spec"
)

// SettingsFragment returns the hooks block for the machine. binary is the path
// to the compiled stull binary the hook should invoke.
func SettingsFragment(m spec.Machine, binary string) (map[string]any, error) {
	if err := check.Validate(m); err != nil {
		return nil, err
	}
	used := map[spec.Trigger]bool{}
	for _, s := range m.States {
		for _, t := range s.On {
			used[t.On] = true
		}
	}
	triggers := make([]string, 0, len(used))
	for t := range used {
		triggers = append(triggers, string(t))
	}
	sort.Strings(triggers)

	command := fmt.Sprintf("%s run --machine %s", binary, m.Name)
	hooks := map[string]any{}
	for _, t := range triggers {
		hooks[t] = []any{map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": command}},
		}}
	}
	return map[string]any{"hooks": hooks}, nil
}

// antigravityTimeout is in seconds. Antigravity's default is 30; 60 matches
// Claude Code's command-hook default, so a cell's model call gets the same room
// on both harnesses. What Antigravity does when a hook overruns is unverified.
const antigravityTimeout = 60

// AntigravityHooks returns the .agents/hooks.json document for the machine,
// under one namespaced key ("stull-<machine>"), plus warnings for effects the
// target will drop. A trigger with no Antigravity event is an error, because
// that transition would never fire and nothing would say so.
func AntigravityHooks(m spec.Machine, binary string) (map[string]any, []string, error) {
	if err := check.Validate(m); err != nil {
		return nil, nil, err
	}
	used := map[spec.Trigger]bool{}
	var warns []string
	for _, s := range m.States {
		for _, t := range s.On {
			used[t.On] = true
			if t.Guard != nil {
				warns = append(warns, unmappedToolReads(s.Name, t.On, t.Guard.Reads)...)
			}
			for _, eff := range t.Do {
				switch eff.(type) {
				case spec.Block:
					if t.On != spec.PreToolUse {
						warns = append(warns, fmt.Sprintf("%s on %s: antigravity can only block PreToolUse; this Block is dropped at run time", s.Name, t.On))
					}
				case spec.Inject:
					warns = append(warns, fmt.Sprintf("%s on %s: antigravity inject is not supported yet; this Inject is dropped at run time", s.Name, t.On))
				}
			}
		}
	}
	command := fmt.Sprintf("%s run --machine %s --target antigravity", binary, m.Name)
	entry := map[string]any{"type": "command", "command": command, "timeout": antigravityTimeout}
	events := map[string]any{}
	var missing []string
	for t := range used {
		native, ok := runtime.AntigravityEvent(t)
		if !ok {
			missing = append(missing, string(t))
			continue
		}
		if runtime.AntigravityToolEvent(native) {
			events[native] = []any{map[string]any{"matcher": ".*", "hooks": []any{entry}}}
		} else {
			events[native] = []any{entry}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, nil, fmt.Errorf("%s: antigravity has no event for %s", m.Name, strings.Join(missing, ", "))
	}
	sort.Strings(warns)
	return map[string]any{"stull-" + m.Name: events}, slices.Compact(warns), nil
}

// unmappedToolReads warns on guard reads the Antigravity tool mapping may not
// satisfy. The tool name a guard compares against sits inside an opaque When,
// so a read of event.tool_name always warns, naming the tools that are mapped;
// a read of a tool_input field no mapping produces (command, for Bash) means
// the guard targets an unmapped tool. On a miss the guard is false and the tool
// runs, with nothing in the log.
func unmappedToolReads(state string, on spec.Trigger, reads []string) []string {
	tools, fields := runtime.AntigravityMapped()
	var out []string
	for _, r := range reads {
		if r == "event.tool_name" {
			out = append(out, fmt.Sprintf("%s on %s: guard reads event.tool_name, and antigravity maps only %s; a guard on any other tool never matches there", state, on, strings.Join(tools, ", ")))
		}
		if r == "event.tool_input.command" {
			out = append(out, fmt.Sprintf("%s on %s: antigravity's send_input types into an already-open shell and is not mapped, so commands sent that way bypass this guard", state, on))
		}
		if f, ok := strings.CutPrefix(r, "event.tool_input."); ok && !fields[f] {
			out = append(out, fmt.Sprintf("%s on %s: guard reads event.tool_input.%s, which no mapped antigravity tool carries; this guard never matches there", state, on, f))
		}
	}
	return out
}

// AntigravityJSON renders AntigravityHooks as indented JSON.
func AntigravityJSON(m spec.Machine, binary string) (string, []string, error) {
	doc, warns, err := AntigravityHooks(m, binary)
	if err != nil {
		return "", nil, err
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	return string(b), warns, err
}

// SettingsJSON renders SettingsFragment as indented JSON.
func SettingsJSON(m spec.Machine, binary string) (string, error) {
	frag, err := SettingsFragment(m, binary)
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(frag, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}
