package convert

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// This file is the Gemini half of the B2 gate. Gemini is the only protocol that
// states the model and the streaming mode outside the body, identifies a tool
// call by function name, and counts thought tokens outside candidatesTokenCount,
// so each of those differences has an assertion here.

const geminiSimple = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`

// TestGeminiModelComesFromThePath pins the one fact Gemini cannot put in the
// body. Without it a Gemini request cannot name the model it wants, and a
// conversion to a body-carried protocol would emit an empty model.
func TestGeminiModelComesFromThePath(t *testing.T) {
	if _, err := ParseRequest(gateway.ProtocolGemini, Facts{}, []byte(geminiSimple)); err == nil {
		t.Fatal("a gemini request without a path model must be refused")
	}
	if _, err := Convert(gateway.ProtocolGemini, gateway.ProtocolChat, Facts{}, []byte(geminiSimple)); err == nil {
		t.Fatal("converting gemini without a path model must be refused")
	}
	req, err := ParseRequest(gateway.ProtocolGemini, Facts{Model: "gemini-x"}, []byte(geminiSimple))
	if err != nil {
		t.Fatal(err)
	}
	if req.Model != "gemini-x" {
		t.Fatalf("the path model must reach the neutral request: %q", req.Model)
	}
	out, err := Convert(gateway.ProtocolGemini, gateway.ProtocolChat, Facts{Model: "gemini-x"}, []byte(geminiSimple))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"model":"gemini-x"`) {
		t.Fatalf("the path model must be written into the target body: %s", out)
	}
}

// TestGeminiStreamIsCarriedByTheURL pins the other out-of-body fact. Gemini has
// no "stream" field: the method name decides, so writing one would be a field
// the API does not define.
func TestGeminiStreamIsCarriedByTheURL(t *testing.T) {
	body := []byte(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	req, err := ParseRequest(gateway.ProtocolChat, Facts{}, body)
	if err != nil {
		t.Fatal(err)
	}
	if !req.Stream {
		t.Fatal("the neutral request must keep the streaming intent")
	}
	out, err := Convert(gateway.ProtocolChat, gateway.ProtocolGemini, Facts{}, body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "stream") {
		t.Fatalf("gemini selects streaming by method name, not a body field: %s", out)
	}
	back, err := ParseRequest(gateway.ProtocolGemini, Facts{Model: "m", Stream: true}, out)
	if err != nil {
		t.Fatal(err)
	}
	if !back.Stream {
		t.Fatal("the streaming mode must come back from the path facts")
	}
}

// TestFactsRejectedForBodyProtocols keeps the facts argument honest: passing it
// for a protocol that states both values in the body would let the body win
// silently, which is exactly the kind of quiet disagreement this package
// refuses.
func TestFactsRejectedForBodyProtocols(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	for _, facts := range []Facts{{Model: "m"}, {Stream: true}} {
		if _, err := ParseRequest(gateway.ProtocolChat, facts, body); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("facts for a body protocol must be refused: %+v", facts)
		}
	}
}

// TestGeminiPartExclusivity pins the five-way part shape. Resolving a part with
// two payloads by field order would drop one of them silently.
func TestGeminiPartExclusivity(t *testing.T) {
	cases := map[string]string{
		"two payloads":      `{"contents":[{"role":"user","parts":[{"text":"a","inlineData":{"mimeType":"image/png","data":"AA"}}]}]}`,
		"no payload":        `{"contents":[{"role":"user","parts":[{}]}]}`,
		"file reference":    `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://b/o"}}]}]}`,
		"thought on call":   `{"contents":[{"role":"model","parts":[{"thought":true,"functionCall":{"name":"f","args":{}}}]}]}`,
		"thought text":      `{"contents":[{"role":"user","parts":[{"text":"a","thought":true}]}]}`,
		"call in user turn": `{"contents":[{"role":"user","parts":[{"functionCall":{"name":"f","args":{}}}]}]}`,
		"unknown role":      `{"contents":[{"role":"tool","parts":[{"text":"a"}]}]}`,
		"empty contents":    `{"contents":[]}`,
		"empty user turn":   `{"contents":[{"role":"user","parts":[]}]}`,
	}
	for name, body := range cases {
		if _, err := ParseRequest(gateway.ProtocolGemini, Facts{Model: "m"}, []byte(body)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s must be refused, got %v", name, err)
		}
	}
}

// TestGeminiThoughtTokensAreAdditive pins the usage arithmetic. thoughtsTokenCount
// sits outside candidatesTokenCount but inside totalTokenCount, so a naive
// mapping makes total disagree with prompt+completion and every thinking model
// fails validation.
func TestGeminiThoughtTokensAreAdditive(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"答"}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":20,"thoughtsTokenCount":30,"totalTokenCount":150}}`)
	resp, err := ParseResponse(gateway.ProtocolGemini, body)
	if err != nil {
		t.Fatalf("thought tokens must not break the usage sum: %v", err)
	}
	if resp.InputTokens != 100 || resp.OutputTokens != 50 || resp.ReasoningTokens != 30 {
		t.Fatalf("thoughts belong to the output count: %+v", resp)
	}
	out, err := EmitResponse(gateway.ProtocolChat, resp)
	if err != nil {
		t.Fatal(err)
	}
	var chat map[string]any
	if err := json.Unmarshal(out, &chat); err != nil {
		t.Fatal(err)
	}
	usage := chat["usage"].(map[string]any)
	if usage["completion_tokens"].(float64) != 50 || usage["total_tokens"].(float64) != 150 {
		t.Fatalf("bad chat usage: %v", usage)
	}
	details := usage["completion_tokens_details"].(map[string]any)
	if details["reasoning_tokens"].(float64) != 30 {
		t.Fatalf("thoughts must survive as reasoning tokens: %v", details)
	}
}

// TestGeminiToolUsePromptTokensAreInput covers the fourth usage class. It is
// additive input, not a separate dimension, so it is folded into the input count
// rather than refused: refusing would break every tool-using Gemini response.
func TestGeminiToolUsePromptTokensAreInput(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"答"}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":100,"toolUsePromptTokenCount":40,"candidatesTokenCount":10,"totalTokenCount":150}}`)
	resp, err := ParseResponse(gateway.ProtocolGemini, body)
	if err != nil {
		t.Fatalf("tool-use prompt tokens are additive input: %v", err)
	}
	if resp.InputTokens != 140 || resp.OutputTokens != 10 {
		t.Fatalf("tool-use prompt tokens must join the input count: %+v", resp)
	}
}

// TestGeminiResponseUsageRoundTrip proves the emitted four counts still add up,
// which is what a reader that trusts totalTokenCount relies on.
func TestGeminiResponseUsageRoundTrip(t *testing.T) {
	chatResp := []byte(`{"id":"r1","model":"m","choices":[{"message":{"content":"答"},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":100,"completion_tokens":50,"total_tokens":150,
		"prompt_tokens_details":{"cached_tokens":40},"completion_tokens_details":{"reasoning_tokens":30}}}`)
	out, err := ConvertResponse(gateway.ProtocolChat, gateway.ProtocolGemini, chatResp)
	if err != nil {
		t.Fatal(err)
	}
	var gem map[string]any
	if err := json.Unmarshal(out, &gem); err != nil {
		t.Fatal(err)
	}
	usage := gem["usageMetadata"].(map[string]any)
	prompt := usage["promptTokenCount"].(float64)
	candidates := usage["candidatesTokenCount"].(float64)
	thoughts := usage["thoughtsTokenCount"].(float64)
	total := usage["totalTokenCount"].(float64)
	if prompt != 100 || candidates != 20 || thoughts != 30 || total != 150 {
		t.Fatalf("the four counts must add up to the total: %v", usage)
	}
	if prompt+candidates+thoughts != total {
		t.Fatalf("totalTokenCount must equal the sum: %v", usage)
	}
	if usage["cachedContentTokenCount"].(float64) != 40 {
		t.Fatalf("cached input must stay a subset of the prompt: %v", usage)
	}
}

// TestGeminiParallelResultsMatchDistinctCalls pins the name-based matching. Two
// parallel calls to the same function arrive as two results with the same name,
// so a matcher that always returns the first call would answer one call twice
// and leave the other unanswered.
func TestGeminiParallelResultsMatchDistinctCalls(t *testing.T) {
	body := []byte(`{"contents":[
		{"role":"user","parts":[{"text":"查两次"}]},
		{"role":"model","parts":[
			{"functionCall":{"name":"lookup","args":{"id":"1"}}},
			{"functionCall":{"name":"lookup","args":{"id":"2"}}}]},
		{"role":"user","parts":[
			{"functionResponse":{"name":"lookup","response":{"result":"A"}}},
			{"functionResponse":{"name":"lookup","response":{"result":"B"}}}]}
	]}`)
	req, err := ParseRequest(gateway.ProtocolGemini, Facts{Model: "m"}, body)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("two results must become two tool turns: %+v", req.Messages)
	}
	if req.Messages[2].ToolCallID == req.Messages[3].ToolCallID {
		t.Fatalf("each result must answer a different call: %+v", req.Messages)
	}
	if err := checkToolFlow(req.Messages); err != nil {
		t.Fatalf("the matched tool flow must be valid: %v", err)
	}
	if _, err := EmitRequest(gateway.ProtocolChat, req); err != nil {
		t.Fatalf("parallel results must convert: %v", err)
	}
}

// TestGeminiResponseRefusals keeps the response side as strict as the request
// side: a shape the neutral form cannot carry is refused, not trimmed.
func TestGeminiResponseRefusals(t *testing.T) {
	cases := map[string]string{
		"two candidates":  `{"candidates":[{"content":{"parts":[{"text":"a"}]}},{"content":{"parts":[{"text":"b"}]}}]}`,
		"blocked prompt":  `{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"promptFeedback":{"blockReason":"SAFETY"}}`,
		"thought output":  `{"candidates":[{"content":{"role":"model","parts":[{"text":"想","thought":true}]}}]}`,
		"bad call args":   `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":"x"}}]}}]}`,
		"unmapped finish": `{"candidates":[{"content":{"parts":[{"text":"a"}]},"finishReason":"MALFORMED_FUNCTION_CALL"}]}`,
		"usage shape":     `{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":1}}`,
		"usage total":     `{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":9}}`,
	}
	for name, body := range cases {
		if _, err := ParseResponse(gateway.ProtocolGemini, []byte(body)); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
}

// TestGeminiToolChoiceModes pins the four-way mapping, including the one that
// has no direct equivalent: ANY with a single allowed name becomes a forced
// function, ANY without one becomes required.
func TestGeminiToolChoiceModes(t *testing.T) {
	cases := []struct {
		mode, name string
		want       string
	}{
		{"AUTO", "", "auto"},
		{"NONE", "", "none"},
		{"ANY", "", "required"},
		{"ANY", "lookup", "function"},
	}
	for _, c := range cases {
		cfg := &geminiFunctionCallingConfig{Mode: c.mode}
		if c.name != "" {
			cfg.AllowedFunctionNames = []string{c.name}
		}
		mode, name, err := geminiToolChoice(cfg)
		if err != nil {
			t.Fatalf("%s/%s: %v", c.mode, c.name, err)
		}
		if mode != c.want || name != c.name {
			t.Fatalf("%s/%s: got %q/%q", c.mode, c.name, mode, name)
		}
	}
	if _, _, err := geminiToolChoice(&geminiFunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"a", "b"}}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("several allowed names have no neutral equivalent")
	}
}
