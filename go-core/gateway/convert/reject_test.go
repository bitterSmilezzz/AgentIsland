package convert

import (
	"errors"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// This file is the gw11.reject gate: every case here must be refused rather
// than silently downgraded. A conversion that loses a capability has to fail
// loudly, so these tests exist to keep the refusal paths alive.

func TestRejectUnknownProtocol(t *testing.T) {
	if _, err := Convert("bogus", gateway.ProtocolChat, []byte(`{}`)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unknown source protocol must fail: %v", err)
	}
	if _, err := Convert(gateway.ProtocolChat, "bogus", []byte(`{"model":"m","messages":[]}`)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unknown target protocol must fail: %v", err)
	}
	valid := `{"id":"r","choices":[{"message":{"content":"a"},"finish_reason":"stop"}]}`
	if _, err := ConvertResponse(gateway.ProtocolChat, "bogus", []byte(valid)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unknown response target must fail: %v", err)
	}
}

func TestRejectInvalidJSON(t *testing.T) {
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(`{`)); err == nil {
		t.Fatal("invalid JSON must fail")
	}
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(`{"model":"m"} {}`)); err == nil {
		t.Fatal("trailing JSON must fail")
	}
}

func TestRejectUnknownRequestField(t *testing.T) {
	cases := map[string]string{
		"chat":      `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`,
		"messages":  `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"u"}}`,
		"responses": `{"model":"m","input":"hi","include":["reasoning.encrypted_content"]}`,
	}
	for name, body := range cases {
		if _, err := ParseRequest(gateway.Protocol(name), []byte(body)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s: unknown field must be refused, got %v", name, err)
		}
	}
}

func TestRejectResponsesWithoutInput(t *testing.T) {
	if _, err := ParseRequest(gateway.ProtocolResponses, []byte(`{"model":"m"}`)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("missing input must be refused: %v", err)
	}
}

func TestRejectResponsesStatefulFields(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":"hi","store":true}`,
		`{"model":"m","input":"hi","previous_response_id":"resp_1"}`,
		`{"model":"m","input":"hi","text":{"format":{"type":"json_object"}}}`,
		`{"model":"m","input":"hi","conversation":"conv_1"}`,
		`{"model":"m","input":[{"type":"reasoning","summary":[]},{"type":"message","role":"user","content":"hi"}]}`,
	} {
		if _, err := ParseRequest(gateway.ProtocolResponses, []byte(body)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("stateful field must be refused: %s", body)
		}
	}
}

func TestRejectToolFlowViolations(t *testing.T) {
	cases := map[string]string{
		"unanswered": `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]}]}`,
		"orphan":     `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"tool","tool_call_id":"c9","content":"x"}]}`,
		"mismatch":   `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c2","content":"x"}]}`,
		"bad-args":   `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"not-json"}}]},{"role":"tool","tool_call_id":"c1","content":"x"}]}`,
	}
	for name, body := range cases {
		if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolResponses, []byte(body)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s must be refused, got %v", name, err)
		}
	}
}

func TestRejectTrailingAssistant(t *testing.T) {
	body := `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"半句"}]}`
	if _, err := Convert(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("prefill semantics must be refused: %v", err)
	}
}

func TestRejectReasoningWithoutEquivalent(t *testing.T) {
	body := `{"model":"m","max_tokens":8,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`
	if _, err := Convert(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body)); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "reasoning") {
		t.Fatalf("chat target must refuse reasoning by name: %v", err)
	}
	if _, err := Convert(gateway.ProtocolMessages, gateway.ProtocolResponses, []byte(body)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("reasoning settings have no equivalent: %v", err)
	}
}

func TestRejectMessagesWithoutMaxTokens(t *testing.T) {
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)); err == nil {
		t.Fatal("messages target requires max_tokens")
	}
}

func TestRejectStopSequencesForResponses(t *testing.T) {
	body := `{"model":"m","max_tokens":8,"stop":["END"],"messages":[{"role":"user","content":"hi"}]}`
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolResponses, []byte(body)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("responses has no stop equivalent: %v", err)
	}
}

func TestRejectMultipleChoices(t *testing.T) {
	if _, err := ParseRequest(gateway.ProtocolChat, []byte(`{"model":"m","n":2,"messages":[{"role":"user","content":"hi"}]}`)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("n>1 must be refused: %v", err)
	}
}

func TestRejectRemoteImageForMessages(t *testing.T) {
	body := `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(body)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("messages needs base64 or a url source object: %v", err)
	}
}

func TestRejectInvalidResponseEnvelope(t *testing.T) {
	cases := []struct {
		proto gateway.Protocol
		body  string
	}{
		{gateway.ProtocolChat, `{"id":"r","choices":[{"message":{"content":"a"},"finish_reason":"stop"},{"message":{"content":"b"},"finish_reason":"stop"}]}`},
		{gateway.ProtocolChat, `{"id":"r","choices":[{"message":{"content":"a"},"finish_reason":"eos"}]}`},
		{gateway.ProtocolChat, `{"id":"r","choices":[{"message":{"content":"a"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":99}}`},
		{gateway.ProtocolMessages, `{"id":"m","content":[{"type":"text","text":"a"}],"stop_reason":"end_turn","usage":{"input_tokens":-1,"output_tokens":2}}`},
		{gateway.ProtocolResponses, `{"id":"x","status":"failed","output":[]}`},
		{gateway.ProtocolResponses, `{"id":"x","status":"completed","output":[{"type":"reasoning","summary":[]}]}`},
	}
	for _, c := range cases {
		target := gateway.ProtocolMessages
		if c.proto == gateway.ProtocolMessages {
			target = gateway.ProtocolResponses
		}
		if _, err := ConvertResponse(c.proto, target, []byte(c.body)); err == nil {
			t.Fatalf("invalid %s envelope must be refused: %s", c.proto, c.body)
		}
	}
}

// TestRejectUnusableCapability pins the capability gate itself. Gemini reports
// "unknown" for reasoning, and unknown is not usable: a caller must not write
// against a support that was never verified. Without this assertion the gate
// could be short-circuited without any test noticing.
func TestRejectUnusableCapability(t *testing.T) {
	req := Request{Reasoning: true}
	err := req.CheckTarget(gateway.ProtocolGemini)
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "reasoning") {
		t.Fatalf("unknown capability must be refused by name: %v", err)
	}
	if err := (Request{}).CheckTarget(gateway.ProtocolChat); err != nil {
		t.Fatalf("supported capabilities must pass: %v", err)
	}
}

func TestRejectUnknownFieldNamesTheField(t *testing.T) {
	_, err := ParseRequest(gateway.ProtocolChat, []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"seed":7}`))
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "seed") {
		t.Fatalf("the field name must be reported: %v", err)
	}
	if strings.Contains(err.Error(), "7") {
		t.Fatalf("the field value must not be echoed: %v", err)
	}
}
