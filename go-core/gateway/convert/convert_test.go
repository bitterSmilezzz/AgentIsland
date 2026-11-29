package convert

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

const chatBody = `{
  "model": "gpt-5",
  "messages": [
    {"role":"system","content":"你是助手"},
    {"role":"user","content":"查一下订单"}
  ],
  "tools": [{"type":"function","function":{"name":"lookup","description":"查订单","parameters":{"type":"object","properties":{"id":{"type":"string"}}}}}],
  "tool_choice": "auto",
  "max_tokens": 512,
  "stream": true
}`

func TestChatToMessages(t *testing.T) {
	out, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if v["system"] != "你是助手" {
		t.Fatalf("system lost: %v", v["system"])
	}
	if v["max_tokens"].(float64) != 512 {
		t.Fatal("max_tokens lost")
	}
	msgs := v["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("system must move out of messages: %d", len(msgs))
	}
	tools := v["tools"].([]any)
	first := tools[0].(map[string]any)
	if first["name"] != "lookup" {
		t.Fatalf("tool name lost: %v", first)
	}
	if _, ok := first["input_schema"]; !ok {
		t.Fatal("schema must map to input_schema")
	}
}

func TestMessagesToChat(t *testing.T) {
	body := `{
  "model":"claude-x","max_tokens":256,"system":"规则",
  "messages":[{"role":"user","content":[{"type":"text","text":"你好"}]}],
  "tools":[{"name":"lookup","description":"查订单","input_schema":{"type":"object"}}]
}`
	out, err := Convert(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	msgs := v["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Fatal("system must become a system message")
	}
	if len(msgs) != 2 {
		t.Fatalf("expected system+user, got %d", len(msgs))
	}
	tools := v["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "lookup" {
		t.Fatalf("tool lost: %v", fn)
	}
}

func TestToolCallsRoundTrip(t *testing.T) {
	body := `{"model":"m","max_tokens":64,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"lookup","input":{"id":"42"}}]}]}`
	toChat, err := Convert(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(toChat), "tool_calls") || !strings.Contains(string(toChat), "call_1") {
		t.Fatalf("tool_use must become tool_calls: %s", toChat)
	}
	back, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, toChat)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), "tool_use") || !strings.Contains(string(back), "call_1") {
		t.Fatalf("tool_calls must become tool_use: %s", back)
	}
}

func TestReasoningRejectedForChatTarget(t *testing.T) {
	body := `{"model":"m","max_tokens":64,"thinking":{"type":"enabled"},"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`
	_, err := Convert(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("thinking must be refused for chat: %v", err)
	}
	if !strings.Contains(err.Error(), "reasoning") {
		t.Fatalf("error must name the capability: %v", err)
	}
}

func TestSameProtocolIsBytePassthrough(t *testing.T) {
	body := []byte(`{"model":"m","unknown_field":123}`)
	out, err := Convert(gateway.ProtocolChat, gateway.ProtocolChat, body)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(body) {
		t.Fatal("same-protocol conversion must not re-serialize")
	}
}

func TestUnknownProtocolRejected(t *testing.T) {
	if _, err := Convert("bogus", gateway.ProtocolChat, []byte(`{}`)); err == nil {
		t.Fatal("unknown source protocol must fail")
	}
	if _, err := Convert(gateway.ProtocolChat, "bogus", []byte(`{"model":"m","messages":[]}`)); err == nil {
		t.Fatal("unknown target protocol must fail")
	}
}

func TestMessagesRequiresMaxTokens(t *testing.T) {
	if _, err := Convert(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)); err == nil {
		t.Fatal("messages target requires max_tokens")
	}
}

func TestResponseChatToMessages(t *testing.T) {
	body := `{"id":"r1","choices":[{"message":{"content":"好的","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{\"id\":\"42\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`
	out, err := ConvertResponse(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "tool_use") || !strings.Contains(string(out), "stop_reason") {
		t.Fatalf("bad conversion: %s", out)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	usage := v["usage"].(map[string]any)
	if usage["input_tokens"].(float64) != 10 {
		t.Fatalf("usage lost: %v", usage)
	}
}

func TestResponseMessagesToChat(t *testing.T) {
	body := `{"id":"m1","content":[{"type":"text","text":"完成"},{"type":"tool_use","id":"c1","name":"lookup","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":7,"output_tokens":3}}`
	out, err := ConvertResponse(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "tool_calls") || !strings.Contains(string(out), "prompt_tokens") {
		t.Fatalf("bad conversion: %s", out)
	}
}
