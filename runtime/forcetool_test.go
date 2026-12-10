package runtime

import (
	"strings"
	"testing"
)

func toolRequest(model string) (anthropicRequest, map[string]any) {
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"a": map[string]any{"type": "string"}, "b": map[string]any{"type": "string"}},
		"required":   []string{"a"},
	}
	return anthropicRequest{
		Model: model, MaxTokens: 1024,
		System: []systemBlock{{Type: "text", Text: "sys"}},
		Tools:  []anthropicTool{{Name: "act", InputSchema: schema}},
	}, schema
}

func TestForceToolKeepsTheForcedCallOnHaiku(t *testing.T) {
	for _, m := range []string{"claude-haiku-5-5", "claude-sonnet-4-6"} {
		r, _ := toolRequest(m)
		forceTool(&r)
		if r.ToolChoice.Type != "tool" || r.ToolChoice.Name != "act" || r.OutputConfig != nil ||
			r.MaxTokens != 1024 || len(r.System) != 1 || r.Tools[0].Strict {
			t.Errorf("%s: request = %+v", m, r)
		}
	}
}

func TestForceToolUsesAStrictAutoToolOnFiveFiveModels(t *testing.T) {
	for _, m := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-2"} {
		r, schema := toolRequest(m)
		forceTool(&r)
		if r.ToolChoice.Type != "auto" || r.OutputConfig["effort"] != "low" || r.MaxTokens != 1024+4096 {
			t.Errorf("%s: request = %+v", m, r)
		}
		in := r.Tools[0].InputSchema
		if !r.Tools[0].Strict || in["additionalProperties"] != false || strings.Join(in["required"].([]string), ",") != "a,b" {
			t.Errorf("%s: tool = %+v", m, r.Tools[0])
		}
		if len(r.System) != 2 || !strings.Contains(r.System[1].Text, "calling the act tool") {
			t.Errorf("%s: system = %+v", m, r.System)
		}
		if _, ok := schema["additionalProperties"]; ok || len(schema["required"].([]string)) != 1 {
			t.Errorf("%s: shared schema modified: %v", m, schema)
		}
	}
}
