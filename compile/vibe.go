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

// vibeTimeout is in seconds, Vibe's own default and Claude Code's.
const vibeTimeout = 60

// VibeHook is one [[hooks]] entry of a Vibe hooks.toml.
type VibeHook struct {
	Name    string
	Type    string
	Command string
	Match   string // "" leaves Vibe's default, every tool or agent
}

// VibeHooks returns the hooks.toml entries for the machine, one per Vibe hook
// type it uses, named stull-<machine>-<type>, plus warnings for effects Vibe
// will drop. A trigger with no Vibe event is an error, because that transition
// would never fire and nothing would say so.
//
// Stop and SubagentStop share Vibe's post_agent. With Stop alone the entry
// matches "main", so a subagent's turn never wakes the machine.
func VibeHooks(m spec.Machine, binary string) ([]VibeHook, []string, error) {
	if err := check.Validate(m); err != nil {
		return nil, nil, err
	}
	used := map[spec.Trigger]bool{}
	var warns []string
	for _, s := range m.States {
		for _, t := range s.On {
			used[t.On] = true
			if t.Guard != nil {
				for _, r := range t.Guard.Reads {
					switch r {
					case "event.tool_name":
						warns = append(warns, fmt.Sprintf("%s on %s: guard reads event.tool_name, and vibe maps only %s; a guard on any other tool never matches there", s.Name, t.On, strings.Join(runtime.VibeMapped(), ", ")))
					case "transcript":
						warns = append(warns, fmt.Sprintf("%s on %s: guard reads the transcript, and vibe's transcript_path is a session folder; the read is empty there", s.Name, t.On))
					}
				}
			}
			for _, eff := range t.Do {
				switch eff.(type) {
				case spec.Block:
					if !runtime.VibeBlocks(t.On) {
						warns = append(warns, fmt.Sprintf("%s on %s: vibe cannot block %s; this Block is dropped at run time", s.Name, t.On, t.On))
					}
				case spec.Inject:
					if !runtime.VibeInjects(t.On) {
						warns = append(warns, fmt.Sprintf("%s on %s: vibe injects only on SessionStart, UserPromptSubmit and PostToolUse; this Inject is dropped at run time", s.Name, t.On))
					}
				}
			}
		}
	}
	for _, c := range m.Cells {
		if slices.Contains(c.Context, spec.NeedTranscript) {
			warns = append(warns, fmt.Sprintf("cell %s reads the transcript, and vibe's transcript_path is a session folder; the cell sees no transcript there", c.Name))
		}
	}

	command := fmt.Sprintf("%s run --machine %s --target vibe", binary, m.Name)
	byType := map[string]VibeHook{}
	var missing []string
	for t := range used {
		native, ok := runtime.VibeEvent(t)
		if !ok {
			missing = append(missing, string(t))
			continue
		}
		h := VibeHook{Name: "stull-" + m.Name + "-" + native, Type: native, Command: command}
		if native == "post_agent" && !used[spec.SubagentStop] {
			h.Match = "main"
		}
		byType[native] = h
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, nil, fmt.Errorf("%s: vibe has no event for %s", m.Name, strings.Join(missing, ", "))
	}
	hooks := make([]VibeHook, 0, len(byType))
	for _, h := range byType {
		hooks = append(hooks, h)
	}
	sort.Slice(hooks, func(i, j int) bool { return hooks[i].Name < hooks[j].Name })
	sort.Strings(warns)
	return hooks, slices.Compact(warns), nil
}

// VibeTOML renders the machine's entries as a hooks.toml block fenced by
// marker comments, which MergeVibe uses to replace it in place.
func VibeTOML(m spec.Machine, binary string) (string, []string, error) {
	hooks, warns, err := VibeHooks(m, binary)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	b.WriteString(vibeBegin(m.Name) + "\n")
	for _, h := range hooks {
		b.WriteString("[[hooks]]\n")
		fmt.Fprintf(&b, "name = %s\n", tomlString(h.Name))
		fmt.Fprintf(&b, "type = %s\n", tomlString(h.Type))
		fmt.Fprintf(&b, "command = %s\n", tomlString(h.Command))
		if h.Match != "" {
			fmt.Fprintf(&b, "match = %s\n", tomlString(h.Match))
		}
		fmt.Fprintf(&b, "timeout = %d.0\n\n", vibeTimeout)
	}
	b.WriteString(vibeEnd(m.Name) + "\n")
	return b.String(), warns, nil
}

func vibeBegin(name string) string {
	return "# >>> stull " + name + " (written by stull install; edits inside are replaced)"
}
func vibeEnd(name string) string { return "# <<< stull " + name }

// tomlString quotes s as a TOML basic string. JSON's string escapes are a
// subset of TOML's, so encoding/json does the quoting.
func tomlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// MergeVibe puts machine m's block into the text of an existing hooks.toml:
// it replaces the block between m's markers, or appends one. It refuses a
// file that names a stull-<machine>- hook outside the markers, since Vibe
// rejects duplicate hook names and the copy outside is not ours to edit.
func MergeVibe(existing string, m spec.Machine, binary string) (string, bool, []string, error) {
	block, warns, err := VibeTOML(m, binary)
	if err != nil {
		return "", false, nil, err
	}
	begin, end := vibeBegin(m.Name), vibeEnd(m.Name)
	var merged string
	if i := strings.Index(existing, begin); i >= 0 {
		j := strings.Index(existing[i:], end)
		if j < 0 {
			return "", false, nil, fmt.Errorf("%s: hooks.toml has the stull %s start marker and no end marker", m.Name, m.Name)
		}
		tail := existing[i+j+len(end):]
		tail = strings.TrimPrefix(tail, "\n")
		merged = existing[:i] + block + tail
	} else {
		if strings.Contains(existing, `"stull-`+m.Name+`-`) {
			return "", false, nil, fmt.Errorf("%s: hooks.toml already names a stull-%s- hook outside stull's markers; remove it first", m.Name, m.Name)
		}
		merged = existing
		if merged != "" && !strings.HasSuffix(merged, "\n") {
			merged += "\n"
		}
		if merged != "" {
			merged += "\n"
		}
		merged += block
	}
	return merged, merged != existing, warns, nil
}
