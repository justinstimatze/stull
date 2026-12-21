package runtime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinstimatze/stull/spec"
)

// AnthropicModel must fail safe without ever reaching the network when it has
// nothing to call with. These paths return "" so the cell falls outside its
// language and the machine takes its fail-safe path.
func TestAnthropicModelFailsSafe(t *testing.T) {
	cell := spec.NewCell("assess", "claude-sonnet-4-6", "Output 'complete' or 'incomplete'.",
		func(raw string) (string, bool) { return raw, raw != "" },
		func(string) bool { return true })

	t.Run("no api key", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "")
		if got := AnthropicModel(cell, nil); got != "" {
			t.Fatalf("want empty on missing key, got %q", got)
		}
	})

	t.Run("no model on cell", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "sk-test-not-used")
		modelless := spec.NewCell("x", "", "instr",
			func(raw string) (string, bool) { return raw, true },
			func(string) bool { return true })
		if got := AnthropicModel(modelless, nil); got != "" {
			t.Fatalf("want empty on cell without model, got %q", got)
		}
	})
}

func grammarSafe() (spec.Grammar, spec.Safety) {
	return func(raw string) (string, bool) { return raw, raw != "" },
		func(string) bool { return true }
}

// An unconfined cell renders a plain completion; a confined cell renders
// structured output over its schema — that is generation-time confinement on
// the wire. The instruction goes in the (cache-breakpointed) system block and
// the context in the user turn.
func TestBuildRequestConfinement(t *testing.T) {
	g, s := grammarSafe()
	schema := map[string]any{"type": "object", "additionalProperties": false}

	plain, err := buildRequest(spec.NewCell("assess", "claude-sonnet-4-6", "do it", g, s), "the context")
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(plain, &req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "format") || strings.Contains(string(plain), "tool") {
		t.Fatalf("unconfined cell must not constrain its output: %s", plain)
	}
	// Instruction is the system block, with a cache breakpoint.
	sys, ok := req["system"].([]any)
	if !ok || len(sys) != 1 {
		t.Fatalf("instruction should be a system block: %s", plain)
	}
	sb := sys[0].(map[string]any)
	if sb["text"] != "do it" || sb["cache_control"] == nil {
		t.Fatalf("system block missing instruction or cache breakpoint: %s", plain)
	}
	// Context is the user turn.
	msgs := req["messages"].([]any)
	if m := msgs[0].(map[string]any); m["content"] != "the context" {
		t.Fatalf("context should be the user turn: %s", plain)
	}

	confined, err := buildRequest(spec.NewConfinedCell("act", "claude-sonnet-4-6", "do it", schema, g, s), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(confined, &req); err != nil {
		t.Fatal(err)
	}
	oc, ok := req["output_config"].(map[string]any)
	if !ok {
		t.Fatalf("confined cell must set output_config: %s", confined)
	}
	if f, ok := oc["format"].(map[string]any); !ok || f["type"] != "json_schema" || f["schema"] == nil {
		t.Fatalf("confined cell must use structured output: %s", confined)
	}
	if strings.Contains(string(confined), "tool") {
		t.Fatalf("confined cell must not use tools: %s", confined)
	}
}

// A cell sees exactly the hook context it declared, bounded — and the transcript
// is read from transcript_path, the gap the live smoke exposed.
func TestAssembleContext(t *testing.T) {
	if got := assembleContext(nil, map[string]any{"prompt": "x"}); got != "" {
		t.Fatalf("a cell that declares nothing gets nothing, got %q", got)
	}

	tf := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(tf, []byte(`{"role":"user","content":"ship the parser"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := map[string]any{"transcript_path": tf, "prompt": "ignored unless declared"}

	got := assembleContext([]spec.ContextNeed{spec.NeedTranscript}, ev)
	if !strings.Contains(got, "ship the parser") || !strings.Contains(got, "<transcript>") {
		t.Fatalf("transcript not injected: %q", got)
	}
	if strings.Contains(got, "ignored unless declared") {
		t.Fatalf("undeclared context leaked in: %q", got)
	}

	// Oversized transcripts are tail-bounded.
	big := filepath.Join(t.TempDir(), "big.jsonl")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), maxTranscriptBytes*2), 0o600); err != nil {
		t.Fatal(err)
	}
	got = assembleContext([]spec.ContextNeed{spec.NeedTranscript}, map[string]any{"transcript_path": big})
	if len(got) > maxTranscriptBytes+200 || !strings.Contains(got, "truncated") {
		t.Fatalf("transcript not bounded: len=%d", len(got))
	}
}

// extractTerm returns the text, which for a confined cell is the structured
// JSON, and "" on a refusal or a confined reply cut off at max_tokens.
func TestExtractTerm(t *testing.T) {
	jsonResp := `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":""},{"type":"text","text":"{\"action\":\"write\"}"}]}`
	if got := extractTerm([]byte(jsonResp), true); got != `{"action":"write"}` {
		t.Fatalf("confined extract = %q", got)
	}

	textResp := `{"content":[{"type":"text","text":"complete"}]}`
	if got := extractTerm([]byte(textResp), false); got != "complete" {
		t.Fatalf("text extract = %q", got)
	}

	// A refusal carries no usable block -> "" -> machine fails safe.
	refusal := `{"content":[{"type":"text","text":""}],"stop_reason":"refusal"}`
	if got := extractTerm([]byte(refusal), true); got != "" {
		t.Fatalf("refusal must yield empty, got %q", got)
	}
	// Truncated structured output -> "".
	cut := `{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"action\":\"wr"}]}`
	if got := extractTerm([]byte(cut), true); got != "" {
		t.Fatalf("truncated JSON must yield empty, got %q", got)
	}
}

// 5.x cells run at low effort with thinking headroom; 4.x cells send no effort.
func TestBuildRequestFiveGen(t *testing.T) {
	g, s := grammarSafe()
	schema := map[string]any{"type": "object", "additionalProperties": false}
	for _, model := range []string{"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-opus-5-5"} {
		var req map[string]any
		body, err := buildRequest(spec.NewConfinedCell("act", model, "do it", schema, g, s), "")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		if oc, ok := req["output_config"].(map[string]any); !ok || oc["effort"] != "low" {
			t.Fatalf("%s cell should run at low effort: %s", model, body)
		}
		if req["max_tokens"].(float64) <= 4096 {
			t.Fatalf("%s cell needs thinking headroom: %s", model, body)
		}
	}
	body, _ := buildRequest(spec.NewCell("assess", "claude-haiku-4-5", "do it", g, s), "")
	if strings.Contains(string(body), "output_config") || maxTokensFor("claude-haiku-4-5") != 1024 {
		t.Fatalf("a 4.x plain cell sends no output_config: %s", body)
	}
}

// strictSchema closes every object, drops the bounds structured outputs
// rejects, and writes properties in required order.
func TestStrictSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"verdict": map[string]any{"type": "string", "enum": []any{"yes", "no"}},
			"name":    map[string]any{"type": "string", "maxLength": 40},
			"items": map[string]any{"type": "array", "maxItems": 3, "minItems": 2,
				"items": map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer", "minimum": 0}}}},
		},
		"required": []any{"name", "verdict"},
	}
	raw, err := strictSchema(schema)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, bad := range []string{"maxLength", "maxItems", "minItems", "minimum"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s kept: %s", bad, got)
		}
	}
	if strings.Count(got, `"additionalProperties":false`) != 2 {
		t.Errorf("objects not closed: %s", got)
	}
	n, v, it := strings.Index(got, `"name"`), strings.Index(got, `"verdict"`), strings.Index(got, `"items":{"items"`)
	if n >= v || v >= it {
		t.Errorf("properties not in required order (name, verdict, then the rest): %s", got)
	}
	if _, ok := schema["additionalProperties"]; ok {
		t.Error("strictSchema changed the caller's schema")
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
}

func TestExtractTermRefusalIsEmpty(t *testing.T) {
	body := `{"stop_reason":"refusal","content":[{"type":"text","text":"I can't help with that."}]}`
	if got := extractTerm([]byte(body), false); got != "" {
		t.Fatalf("refusal should yield an empty term, got %q", got)
	}
}
