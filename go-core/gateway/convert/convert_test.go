package convert

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

const chatFull = `{
  "model": "gpt-5",
  "messages": [
    {"role": "system", "content": "你是助手"},
    {"role": "user", "content": "查一下订单"},
    {"role": "assistant", "content": "", "tool_calls": [
      {"id": "c1", "type": "function", "function": {"name": "lookup", "arguments": "{\"id\":\"42\"}"}}
    ]},
    {"role": "tool", "tool_call_id": "c1", "content": "已发货"}
  ],
  "tools": [{"type": "function", "function": {"name": "lookup", "description": "查订单", "parameters": {"type": "object", "properties": {"id": {"type": "string"}}}}}],
  "tool_choice": "auto",
  "max_tokens": 512,
  "temperature": 0.2,
  "top_p": 0.9
}`

const messagesFull = `{
  "model": "claude-x",
  "max_tokens": 512,
  "system": "你是助手",
  "temperature": 0.2,
  "top_p": 0.9,
  "messages": [
    {"role": "user", "content": [{"type": "text", "text": "查一下订单"}]},
    {"role": "assistant", "content": [{"type": "tool_use", "id": "c1", "name": "lookup", "input": {"id": "42"}}]},
    {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "c1", "content": "已发货"}]}
  ],
  "tools": [{"name": "lookup", "description": "查订单", "input_schema": {"type": "object", "properties": {"id": {"type": "string"}}}}],
  "tool_choice": {"type": "auto"}
}`

const responsesFull = `{
  "model": "gpt-5",
  "instructions": "你是助手",
  "temperature": 0.2,
  "top_p": 0.9,
  "max_output_tokens": 512,
  "input": [
    {"type": "message", "role": "user", "content": "查一下订单"},
    {"type": "message", "role": "assistant", "content": ""},
    {"type": "function_call", "call_id": "c1", "name": "lookup", "arguments": "{\"id\":\"42\"}"},
    {"type": "function_call_output", "call_id": "c1", "output": "已发货"}
  ],
  "tools": [{"type": "function", "name": "lookup", "description": "查订单", "parameters": {"type": "object", "properties": {"id": {"type": "string"}}}}],
  "tool_choice": "auto"
}`

const geminiFull = `{
  "systemInstruction": {"parts": [{"text": "你是助手"}]},
  "generationConfig": {"maxOutputTokens": 512, "temperature": 0.2, "topP": 0.9},
  "contents": [
    {"role": "user", "parts": [{"text": "查一下订单"}]},
    {"role": "model", "parts": [{"functionCall": {"name": "lookup", "args": {"id": "42"}}}]},
    {"role": "user", "parts": [{"functionResponse": {"name": "lookup", "response": {"result": "已发货"}}}]}
  ],
  "tools": [{"functionDeclarations": [{"name": "lookup", "description": "查订单", "parameters": {"type": "object", "properties": {"id": {"type": "string"}}}}]}],
  "toolConfig": {"functionCallingConfig": {"mode": "AUTO"}}
}`

var bodies = map[gateway.Protocol]string{
	gateway.ProtocolChat:      chatFull,
	gateway.ProtocolMessages:  messagesFull,
	gateway.ProtocolResponses: responsesFull,
	gateway.ProtocolGemini:    geminiFull,
}

// TestProtocolMatrix walks all sixteen ordered pairs. Every cell is either a
// byte-preserving passthrough, a conversion that re-parses to the same neutral
// request, or an explicit refusal. No cell may silently drop semantics.
func TestProtocolMatrix(t *testing.T) {
	for _, from := range gateway.AllProtocols() {
		for _, to := range gateway.AllProtocols() {
			from, to := from, to
			t.Run(string(from)+"_to_"+string(to), func(t *testing.T) {
				body := []byte(bodies[from])
				if body == nil {
					body = []byte(`{"model":"m","contents":[{"parts":[{"text":"hi"}]}]}`)
				}
				facts := factsFor(from)
				out, err := Convert(from, to, facts, body)
				if from == to {
					if err != nil || string(out) != string(body) {
						t.Fatalf("passthrough must be byte identical: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("conversion failed: %v", err)
				}
				geminiPair := from == gateway.ProtocolGemini || to == gateway.ProtocolGemini
				want, err := ParseRequest(from, facts, body)
				if err != nil {
					t.Fatalf("parse source: %v", err)
				}
				got, err := ParseRequest(to, factsFor(to), out)
				if err != nil {
					t.Fatalf("emitted body must parse as %s: %v\n%s", to, err, out)
				}
				if geminiPair {
					// Gemini invents tool-call ids, and a Gemini target keeps the
					// model out of the body, so compare everything else: roles,
					// text, tool names and args.
					dropModel := to == gateway.ProtocolGemini
					if !reflect.DeepEqual(geminiShape(canonical(t, want), dropModel), geminiShape(canonical(t, got), dropModel)) {
						t.Fatalf("gemini round trip changed the request\nwant %+v\ngot  %+v", geminiShape(want, dropModel), geminiShape(got, dropModel))
					}
					return
				}
				if !reflect.DeepEqual(canonical(t, want), canonical(t, got)) {
					t.Fatalf("round trip changed the request\nwant %+v\ngot  %+v", want, got)
				}
			})
		}
	}
}

// factsFor is what the HTTP layer knows before it reads the body. Only Gemini
// states any of it outside the body.
func factsFor(p gateway.Protocol) Facts {
	if p == gateway.ProtocolGemini {
		return Facts{Model: "gemini-x"}
	}
	return Facts{}
}

// conv is Convert for a body that names its own model, which is every protocol
// except Gemini.
func conv(from, to gateway.Protocol, body []byte) ([]byte, error) {
	return Convert(from, to, Facts{}, body)
}

// parse is ParseRequest for a body that names its own model.
func parse(from gateway.Protocol, body []byte) (Request, error) {
	return ParseRequest(from, Facts{}, body)
}

// geminiShape drops what Gemini cannot carry: the model when Gemini is the
// target (it lives in the URL path) and tool-call ids (it identifies calls by
// function name).
func geminiShape(req Request, dropModel bool) Request {
	if dropModel {
		req.Model = ""
	}
	ids := map[string]string{}
	for i := range req.Messages {
		for j := range req.Messages[i].ToolCalls {
			old := req.Messages[i].ToolCalls[j].ID
			ids[old] = fmt.Sprintf("call_%d", len(ids))
			req.Messages[i].ToolCalls[j].ID = ids[old]
		}
	}
	for i := range req.Messages {
		if req.Messages[i].ToolCallID != "" {
			req.Messages[i].ToolCallID = ids[req.Messages[i].ToolCallID]
		}
	}
	return req
}

// canonical compacts every raw JSON field so two encodings of the same schema
// compare equal; these tests care about semantics, not spacing.
func canonical(t *testing.T, req Request) Request {
	t.Helper()
	for i := range req.Tools {
		var v any
		if err := json.Unmarshal(req.Tools[i].Schema, &v); err == nil {
			compact, _ := json.Marshal(v)
			req.Tools[i].Schema = compact
		}
	}
	for i := range req.Messages {
		for j := range req.Messages[i].ToolCalls {
			var v any
			if err := json.Unmarshal(req.Messages[i].ToolCalls[j].Args, &v); err == nil {
				compact, _ := json.Marshal(v)
				req.Messages[i].ToolCalls[j].Args = compact
			}
		}
	}
	return req
}

func TestResponsesNativePassthrough(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi","store":false}`)
	out, err := conv(gateway.ProtocolResponses, gateway.ProtocolResponses, body)
	if err != nil || string(out) != string(body) {
		t.Fatalf("same protocol must not re-serialize: %v", err)
	}
}

func TestResponsesInputString(t *testing.T) {
	req, err := parse(gateway.ProtocolResponses, []byte(`{"model":"m","input":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 1 || req.Messages[0].Parts[0].Text != "hi" {
		t.Fatalf("input string must become one user turn: %+v", req.Messages)
	}
}

func TestImageConversion(t *testing.T) {
	data := "data:image/png;base64,AAAA"
	chatBody := `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"看图"},{"type":"image_url","image_url":{"url":"` + data + `"}}]}]}`
	out, err := conv(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"type":"base64"`) || !strings.Contains(string(out), `"media_type":"image/png"`) {
		t.Fatalf("data URL must become a base64 source: %s", out)
	}
	back, err := conv(gateway.ProtocolMessages, gateway.ProtocolChat, out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), data) {
		t.Fatalf("base64 source must become a data URL: %s", back)
	}
	remote := `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}`
	if _, err := conv(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(remote)); err != nil {
		t.Fatalf("remote image is expressible in chat: %v", err)
	}
}

func TestResponseConversionUsage(t *testing.T) {
	chatResp := `{"id":"r1","model":"gpt-5","choices":[{"message":{"role":"assistant","content":"好"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}`
	out, err := ConvertResponse(gateway.ProtocolChat, gateway.ProtocolMessages, []byte(chatResp))
	if err != nil {
		t.Fatal(err)
	}
	var msg map[string]any
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatal(err)
	}
	usage := msg["usage"].(map[string]any)
	if usage["input_tokens"].(float64) != 6 || usage["cache_read_input_tokens"].(float64) != 4 {
		t.Fatalf("cached input must be split out: %v", usage)
	}
	if msg["stop_reason"] != "end_turn" {
		t.Fatalf("stop must map to end_turn: %v", msg["stop_reason"])
	}

	msgResp := `{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"完成"},{"type":"tool_use","id":"c1","name":"lookup","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":6,"output_tokens":3,"cache_read_input_tokens":4,"cache_creation_input_tokens":2}}`
	out, err = ConvertResponse(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(msgResp))
	if err != nil {
		t.Fatal(err)
	}
	var chat map[string]any
	if err := json.Unmarshal(out, &chat); err != nil {
		t.Fatal(err)
	}
	u := chat["usage"].(map[string]any)
	if u["prompt_tokens"].(float64) != 12 {
		t.Fatalf("prompt tokens must total every input class: %v", u)
	}
	choice := chat["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("tool_use must map to tool_calls: %v", choice["finish_reason"])
	}
}

func TestResponseConversionToResponses(t *testing.T) {
	msgResp := `{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"完成"}],"stop_reason":"end_turn","usage":{"input_tokens":6,"output_tokens":3,"cache_read_input_tokens":4}}`
	out, err := ConvertResponse(gateway.ProtocolMessages, gateway.ProtocolResponses, []byte(msgResp))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	if v["object"] != "response" || v["status"] != "completed" {
		t.Fatalf("bad envelope: %v", v)
	}
	output := v["output"].([]any)[0].(map[string]any)
	if output["type"] != "message" {
		t.Fatalf("text must become a message item: %v", output)
	}
	usage := v["usage"].(map[string]any)
	if usage["input_tokens"].(float64) != 10 || usage["output_tokens"].(float64) != 3 {
		t.Fatalf("usage must be total input: %v", usage)
	}

	respBody := `{"id":"resp_1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":9,"output_tokens":2,"total_tokens":11}}`
	out, err = ConvertResponse(gateway.ProtocolResponses, gateway.ProtocolChat, []byte(respBody))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"content":"hi"`) || !strings.Contains(string(out), `"prompt_tokens":9`) {
		t.Fatalf("bad chat emission: %s", out)
	}
}

func TestResponseToolCallsRoundTrip(t *testing.T) {
	chatResp := `{"id":"r1","model":"gpt-5","choices":[{"message":{"role":"assistant","content":"查一下","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{\"id\":\"42\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
	toResp, err := ConvertResponse(gateway.ProtocolChat, gateway.ProtocolResponses, []byte(chatResp))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(toResp), "function_call") || !strings.Contains(string(toResp), "c1") {
		t.Fatalf("tool call must become a function_call item: %s", toResp)
	}
	back, err := ConvertResponse(gateway.ProtocolResponses, gateway.ProtocolChat, toResp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), "tool_calls") || !strings.Contains(string(back), "c1") {
		t.Fatalf("function_call must return to tool_calls: %s", back)
	}
}

// TestToolErrorFlagIsPreservedWherePossible covers the one deliberate loss in
// the tool path: only Messages has an is_error field. A failed tool result must
// still convert (Claude Code sends one whenever a tool fails), keep its text,
// and restore the flag when it comes back to Messages.
func TestToolErrorFlagIsPreservedWherePossible(t *testing.T) {
	body := `{"model":"m","max_tokens":8,"messages":[
		{"role":"user","content":[{"type":"text","text":"查订单"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","is_error":true,"content":"订单不存在"}]}
	]}`
	req, err := parse(gateway.ProtocolMessages, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 3 || !req.Messages[2].ToolError {
		t.Fatalf("the error flag must survive parsing: %+v", req.Messages)
	}
	out, err := conv(gateway.ProtocolMessages, gateway.ProtocolChat, []byte(body))
	if err != nil {
		t.Fatalf("a failed tool result must still convert: %v", err)
	}
	if !strings.Contains(string(out), "订单不存在") {
		t.Fatalf("the error text must be kept: %s", out)
	}
	back, err := EmitRequest(gateway.ProtocolMessages, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), `"is_error":true`) {
		t.Fatalf("the flag must be restored for messages: %s", back)
	}
}
