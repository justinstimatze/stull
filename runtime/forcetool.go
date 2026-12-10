package runtime

import (
	"sort"
	"strings"
)

// noForcedTool lists model prefixes that reject tool_choice type "tool" with a
// 400 (Sonnet, Opus and Fable 5.5). Haiku 5.5 and older accept the forced call.
// This is the only place the list lives.
var noForcedTool = []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5"}

func rejectsForcedTool(model string) bool {
	for _, p := range noForcedTool {
		if strings.HasPrefix(model, p) {
			return true
		}
	}
	return false
}

// forceTool makes r answer only through its single tool, which carries a schema
// already. Models that accept a forced call get tool_choice tool. The others get
// the tool strict with a closed schema, tool_choice auto, effort low, 4096 extra
// max_tokens for thinking, and a trailing system line asking for exactly one
// call. The caller's schema map is copied, not modified.
func forceTool(r *anthropicRequest) {
	t := r.Tools[0]
	if !rejectsForcedTool(r.Model) {
		r.ToolChoice = &anthropicToolChoice{Type: "tool", Name: t.Name}
		return
	}
	t.Strict = true
	t.InputSchema = closedSchema(t.InputSchema)
	r.Tools = []anthropicTool{t}
	r.ToolChoice = &anthropicToolChoice{Type: "auto"}
	r.OutputConfig = map[string]any{"effort": "low"}
	r.MaxTokens += 4096
	r.System = append(append([]systemBlock(nil), r.System...), systemBlock{
		Type: "text", Text: "Answer only by calling the " + t.Name + " tool, exactly once.",
	})
}

// closedSchema copies an object schema with additionalProperties false and
// every property required, as strict tools demand.
func closedSchema(s map[string]any) map[string]any {
	out := make(map[string]any, len(s)+1)
	for k, v := range s {
		out[k] = v
	}
	out["additionalProperties"] = false
	if props, ok := s["properties"].(map[string]any); ok {
		req := make([]string, 0, len(props))
		for k := range props {
			req = append(req, k)
		}
		sort.Strings(req)
		out["required"] = req
	}
	return out
}
