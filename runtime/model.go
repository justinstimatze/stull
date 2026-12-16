package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/stull/spec"
)

// maxTranscriptBytes bounds how much of a transcript a cell sees. Stop-hook
// transcripts grow without limit; an unbounded read would blow the context
// window and the token bill. We keep the *tail* (recent turns matter most for
// "is the task done now?") — note this deliberately forgoes transcript-prefix
// prompt caching, which would need a stable head instead. See buildRequest.
const maxTranscriptBytes = 60_000

// AnthropicModel binds the Model seam to the Anthropic Messages API using only
// the standard library. The cell's instruction is the (frozen) system prompt;
// the hook context it declared via Reading(...) is assembled into the user turn;
// Grammar/Safety then decide whether the output may reach control flow.
//
// If the cell carries a Schema, the call is generation-time confined: structured
// output over that schema, so the model *can only* emit a value in L (the raw
// handed back is that JSON). Without a Schema it is plain text and Grammar is
// the sole guarantee.
//
// Total and fail-safe: every failure path — no API key, a network error, a
// non-200, a refusal, an unreadable transcript — yields "" (outside any
// non-trivial L), so the machine fails safe. Bounded by a client timeout so a
// hung API can't wedge the hook. Never panics, never blocks unbounded.
func AnthropicModel(c spec.Cell, rctx *spec.Context) string {
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" || c.Model == "" {
		return ""
	}

	var ev map[string]any
	if rctx != nil {
		ev = rctx.Event
	}
	body, err := buildRequest(c, assembleContext(c.Context, ev))
	if err != nil {
		return ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	return extractTerm(respBody, c.Schema != nil)
}

// assembleContext renders the hook context a cell declared into the user turn.
// It reads files (transcript_path) and is fail-open: anything missing is simply
// omitted, which makes the cell fail safe rather than act on partial input.
func assembleContext(needs []spec.ContextNeed, ev map[string]any) string {
	if len(needs) == 0 || ev == nil {
		return ""
	}
	var b strings.Builder
	for _, n := range needs {
		switch n {
		case spec.NeedPrompt:
			if p := asString(ev["prompt"]); p != "" {
				fmt.Fprintf(&b, "<prompt>\n%s\n</prompt>\n", p)
			}
		case spec.NeedEvent:
			if j, err := json.Marshal(ev); err == nil {
				fmt.Fprintf(&b, "<event>\n%s\n</event>\n", j)
			}
		case spec.NeedTranscript:
			if s := transcriptTail(ev); s != "" {
				fmt.Fprintf(&b, "<transcript>\n%s\n</transcript>\n", s)
			}
		}
	}
	return b.String()
}

// transcriptTail reads transcript_path and returns its tail, bounded by
// maxTranscriptBytes. Fail-open: a missing path or unreadable file yields "", so
// a guard or cell that depends on the transcript simply fails safe. Shared by
// assembleContext (cell user-turn) and LoadContext (deterministic transcript
// guards), so both see exactly the same bounded text.
func transcriptTail(ev map[string]any) string {
	if ev == nil {
		return ""
	}
	tp := asString(ev["transcript_path"])
	if tp == "" {
		return ""
	}
	data, err := os.ReadFile(tp)
	if err != nil {
		return ""
	}
	s := string(data)
	if len(s) > maxTranscriptBytes {
		s = "…(earlier turns truncated)…\n" + s[len(s)-maxTranscriptBytes:]
	}
	return s
}

// buildRequest renders the Messages API request. The cell instruction is the
// system block (frozen across hook fires, role-defining); the assembled context
// is the user turn (what varies). A confined cell adds structured output
// (output_config.format) over its schema, so the reply text can only be JSON in
// L, on every current model.
//
// The instruction carries a 1h-TTL cache_control breakpoint. Hooks fire minutes
// apart, so the default 5-min ephemeral cache expires *between* fires and the
// instruction is re-billed every time; the 1h TTL keeps it warm across a
// working session. It only actually caches once it exceeds the model's minimum
// cacheable prefix (a one-line instruction won't, harmlessly). Only the
// per-fire context (the user turn) is newly billed.
func buildRequest(c spec.Cell, userContext string) ([]byte, error) {
	if strings.TrimSpace(userContext) == "" {
		userContext = "(no additional context provided)"
	}
	r := anthropicRequest{
		Model:     c.Model,
		MaxTokens: maxTokensFor(c.Model),
		System: []systemBlock{{
			Type: "text", Text: c.Instructions,
			CacheControl: &cacheControl{Type: "ephemeral", TTL: "1h"},
		}},
		Messages: []anthropicMessage{{Role: "user", Content: userContext}},
	}
	oc := &outputConfig{}
	if c.Schema != nil {
		schema, err := strictSchema(c.Schema)
		if err != nil {
			return nil, err
		}
		oc.Format = &outputFormat{Type: "json_schema", Schema: schema}
	}
	if fiveGenModel.MatchString(c.Model) {
		// 5.x models think adaptively by default; low effort keeps a
		// classification cell cheap.
		oc.Effort = "low"
	}
	if oc.Format != nil || oc.Effort != "" {
		r.OutputConfig = oc
	}
	return json.Marshal(r)
}

// strictSchema renders a cell schema the way structured outputs needs it:
// every object closed with additionalProperties false (the API returns a 400
// without it, and the cell would then fail safe on every fire), the numeric,
// length and size bounds it rejects removed (Grammar and Safety still check
// them), and each object's properties written in its required order. Output is
// generated in property order, so a field that depends on another must come
// after it; Go would otherwise write them alphabetically.
func strictSchema(schema map[string]any) (json.RawMessage, error) {
	var b bytes.Buffer
	if err := writeSchema(&b, schema); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// unsupportedSchemaKeys are the JSON Schema keywords structured outputs rejects.
var unsupportedSchemaKeys = map[string]bool{
	"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
	"multipleOf": true, "minLength": true, "maxLength": true, "maxItems": true,
}

func writeSchema(b *bytes.Buffer, v any) error {
	switch node := v.(type) {
	case map[string]any:
		node = closeObject(node)
		keys := make([]string, 0, len(node))
		for k := range node {
			if unsupportedSchemaKeys[k] {
				continue
			}
			if k == "minItems" {
				if n, ok := node[k].(float64); ok && n > 1 {
					continue
				}
				if n, ok := node[k].(int); ok && n > 1 {
					continue
				}
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			var err error
			if k == "properties" {
				err = writeProperties(b, node[k], node["required"])
			} else {
				err = writeSchema(b, node[k])
			}
			if err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range node {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeSchema(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	default:
		vb, err := json.Marshal(node)
		if err != nil {
			return err
		}
		b.Write(vb)
	}
	return nil
}

// closeObject adds additionalProperties false to an object schema that does
// not set it, on a copy.
func closeObject(node map[string]any) map[string]any {
	_, hasProps := node["properties"]
	if node["type"] != "object" && !hasProps {
		return node
	}
	if _, set := node["additionalProperties"]; set {
		return node
	}
	out := make(map[string]any, len(node)+1)
	for k, v := range node {
		out[k] = v
	}
	out["additionalProperties"] = false
	return out
}

// writeProperties writes a properties map with the required names first, in
// their listed order, then the rest sorted.
func writeProperties(b *bytes.Buffer, props, required any) error {
	pm, ok := props.(map[string]any)
	if !ok {
		return writeSchema(b, props)
	}
	var order []string
	seen := map[string]bool{}
	var req []string
	switch r := required.(type) {
	case []any:
		for _, x := range r {
			if s, ok := x.(string); ok {
				req = append(req, s)
			}
		}
	case []string:
		req = r
	}
	for _, name := range req {
		if _, ok := pm[name]; ok && !seen[name] {
			order = append(order, name)
			seen[name] = true
		}
	}
	var rest []string
	for k := range pm {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	order = append(order, rest...)
	b.WriteByte('{')
	for i, k := range order {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		if err := writeSchema(b, pm[k]); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

// fiveGenModel matches Claude 5.x ids (claude-haiku-5-5, claude-opus-5,
// claude-fable-5-2) and not 4.x ids ending in -5, such as claude-haiku-4-5.
var fiveGenModel = regexp.MustCompile(`^claude-[a-z]+-5(-|$)`)

// maxTokensFor is 1024 scaled for the 5.x tokenizer (about 1.3x the tokens
// for the same text), plus 4096 of headroom for the adaptive thinking 5.x
// models do by default.
func maxTokensFor(model string) int {
	if fiveGenModel.MatchString(model) {
		return 1024*13/10 + 1 + 4096
	}
	return 1024
}

// extractTerm pulls the raw completion from a Messages API response body: the
// concatenated text blocks, which for a confined cell is the structured-output
// JSON (Grammar parses that). A refusal, or a confined reply cut off at
// max_tokens (incomplete JSON), yields "" so the cell falls outside its
// language and the machine fails safe.
func extractTerm(respBody []byte, confined bool) string {
	var out anthropicResponse
	if json.Unmarshal(respBody, &out) != nil || out.StopReason == "refusal" {
		return ""
	}
	if confined && out.StopReason == "max_tokens" {
		return ""
	}
	var text string
	for _, b := range out.Content {
		if b.Type == "text" {
			text += b.Text
		}
	}
	return text
}

// Anthropic Messages API wire types (the subset stull uses). No
// temperature/top_p/budget_tokens are sent — all 400 on Opus 4.8 and later.
// Thinking is never configured: 4.x models default to off, and 5.x models
// think adaptively at the low effort set above.
type anthropicRequest struct {
	Model        string             `json:"model"`
	MaxTokens    int                `json:"max_tokens"`
	System       []systemBlock      `json:"system,omitempty"`
	Messages     []anthropicMessage `json:"messages"`
	OutputConfig *outputConfig      `json:"output_config,omitempty"`
}

type outputConfig struct {
	Effort string        `json:"effort,omitempty"`
	Format *outputFormat `json:"format,omitempty"`
}

type outputFormat struct {
	Type   string          `json:"type"` // "json_schema"
	Schema json.RawMessage `json:"schema"`
}

type systemBlock struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl *cacheControl `json:"cache_control,omitempty"`
}

type cacheControl struct {
	Type string `json:"type"`          // "ephemeral"
	TTL  string `json:"ttl,omitempty"` // "" = default 5m; "1h" = extended (hooks fire minutes apart)
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResponse struct {
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}
