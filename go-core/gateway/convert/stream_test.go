package convert

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// This file is the gw11.stream gate: a frame from the upstream protocol must
// become the client protocol's own frame sequence, with the terminator and the
// usage accounting in the place that protocol puts them.

// signature renders one frame as a compact, assertable string so a sequence of
// frames can be compared in one line.
func signature(t *testing.T, frame []byte) string {
	t.Helper()
	text := strings.TrimSuffix(string(frame), "\n\n")
	if text == "data: [DONE]" {
		return "chat:done"
	}
	event, payload := "", text
	if strings.HasPrefix(text, "event: ") {
		rest := strings.TrimPrefix(text, "event: ")
		event, payload, _ = strings.Cut(rest, "\ndata: ")
	} else if strings.HasPrefix(text, "data: ") {
		payload = strings.TrimPrefix(text, "data: ")
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(payload), &v); err != nil {
		t.Fatalf("frame is not JSON: %q", text)
	}
	if event != "" {
		switch v["type"] {
		case "message_start":
			usage := v["message"].(map[string]any)["usage"].(map[string]any)
			return "msg:message_start:" + num(usage["input_tokens"])
		case "content_block_start":
			block := v["content_block"].(map[string]any)
			if block["type"] == "tool_use" {
				return "msg:block_start:" + num(v["index"]) + ":tool_use:" + block["name"].(string)
			}
			return "msg:block_start:" + num(v["index"]) + ":text"
		case "content_block_delta":
			delta := v["delta"].(map[string]any)
			if delta["type"] == "input_json_delta" {
				return "msg:delta:" + num(v["index"]) + ":input_json:" + delta["partial_json"].(string)
			}
			return "msg:delta:" + num(v["index"]) + ":text:" + delta["text"].(string)
		case "content_block_stop":
			return "msg:block_stop:" + num(v["index"])
		case "message_delta":
			delta := v["delta"].(map[string]any)
			usage := v["usage"].(map[string]any)
			return "msg:message_delta:" + delta["stop_reason"].(string) + ":" + num(usage["output_tokens"])
		case "message_stop":
			return "msg:message_stop"
		}
	}
	// Chat chunks.
	if _, ok := v["usage"]; ok {
		usage := v["usage"].(map[string]any)
		return "chat:usage:" + num(usage["prompt_tokens"]) + "/" + num(usage["completion_tokens"])
	}
	choice := v["choices"].([]any)[0].(map[string]any)
	delta := choice["delta"].(map[string]any)
	if finish, ok := choice["finish_reason"]; ok && finish != nil {
		return "chat:finish:" + finish.(string)
	}
	if calls, ok := delta["tool_calls"]; ok {
		call := calls.([]any)[0].(map[string]any)
		function := call["function"].(map[string]any)
		if _, ok := function["name"]; ok {
			return "chat:tool_start:" + num(call["index"]) + ":" + call["id"].(string) + ":" + function["name"].(string)
		}
		return "chat:tool_args:" + num(call["index"]) + ":" + function["arguments"].(string)
	}
	if content, ok := delta["content"]; ok {
		return "chat:content:" + content.(string)
	}
	return "chat:empty"
}

func num(v any) string {
	switch n := v.(type) {
	case float64:
		return strings.TrimSuffix(strings.TrimSuffix(jsonNumber(n), ".0"), ".")
	case nil:
		return "null"
	}
	return "?"
}

func jsonNumber(n float64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// runStream feeds upstream payloads through the parser and the writer and
// returns the client frames as signatures.
func runStream(t *testing.T, from, to gateway.Protocol, payloads []string) []string {
	t.Helper()
	parser, err := NewStreamParser(from)
	if err != nil {
		t.Fatalf("parser: %v", err)
	}
	writer, err := NewStreamWriter(to, StreamMeta{Model: "m"})
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	var out []string
	for _, payload := range payloads {
		deltas, err := parser.Parse([]byte(payload))
		if err != nil {
			t.Fatalf("parse %s: %v", payload, err)
		}
		for _, delta := range deltas {
			frames, err := writer.Write(delta)
			if err != nil {
				t.Fatalf("write %s: %v", delta.Kind, err)
			}
			for _, frame := range frames {
				out = append(out, signature(t, frame))
			}
		}
	}
	frames, err := writer.Close()
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	for _, frame := range frames {
		out = append(out, signature(t, frame))
	}
	return out
}

func requireFrames(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("frame sequence\n got: %v\nwant: %v", got, want)
	}
}

// TestStreamChatToMessages covers the text path and the accounting rule: a Chat
// upstream reports usage last, so message_start carries 0 and message_delta
// carries the real counts.
func TestStreamChatToMessages(t *testing.T) {
	payloads := []string{
		`{"choices":[{"delta":{"role":"assistant","content":"He"}}]}`,
		`{"choices":[{"delta":{"content":"llo"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
	}
	got := runStream(t, gateway.ProtocolChat, gateway.ProtocolMessages, payloads)
	requireFrames(t, got,
		"msg:message_start:0",
		"msg:block_start:0:text",
		"msg:delta:0:text:He",
		"msg:delta:0:text:llo",
		"msg:block_stop:0",
		"msg:message_delta:end_turn:5",
		"msg:message_stop",
	)
}

// TestStreamMessagesToChat covers the reverse direction, including the usage
// chunk and the terminator that a Chat client waits for.
func TestStreamMessagesToChat(t *testing.T) {
	payloads := []string{
		`{"type":"message_start","message":{"usage":{"input_tokens":7,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	}
	got := runStream(t, gateway.ProtocolMessages, gateway.ProtocolChat, payloads)
	requireFrames(t, got,
		"chat:content:Hi",
		"chat:finish:stop",
		"chat:usage:7/3",
		"chat:done",
	)
}

// TestStreamToolCallsBothWays pins the tool path, where the two protocols number
// calls differently: Messages numbers content blocks, Chat numbers tool calls.
func TestStreamToolCallsBothWays(t *testing.T) {
	t.Run("messages to chat", func(t *testing.T) {
		payloads := []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu_1","name":"lookup"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"id\":\"42\"}"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`,
		}
		got := runStream(t, gateway.ProtocolMessages, gateway.ProtocolChat, payloads)
		requireFrames(t, got,
			"chat:tool_start:0:tu_1:lookup",
			`chat:tool_args:0:{"id":"42"}`,
			"chat:finish:tool_calls",
			"chat:done",
		)
	})
	t.Run("chat to messages", func(t *testing.T) {
		payloads := []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"lookup","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"id\":\"42\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}
		got := runStream(t, gateway.ProtocolChat, gateway.ProtocolMessages, payloads)
		requireFrames(t, got,
			"msg:message_start:0",
			"msg:block_start:0:tool_use:lookup",
			`msg:delta:0:input_json:{"id":"42"}`,
			"msg:block_stop:0",
			"msg:message_delta:tool_use:0",
			"msg:message_stop",
		)
	})
}

// TestStreamToolIndexMapping proves a text block before a tool call does not
// leak the Messages block number into the Chat tool index: a Chat client groups
// fragments by a zero-based tool index.
func TestStreamToolIndexMapping(t *testing.T) {
	payloads := []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"先查"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"lookup"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
	}
	got := runStream(t, gateway.ProtocolMessages, gateway.ProtocolChat, payloads)
	requireFrames(t, got,
		"chat:content:先查",
		"chat:tool_start:0:tu_1:lookup",
		"chat:tool_args:0:{}",
		"chat:finish:tool_calls",
		"chat:done",
	)
}

// TestStreamRefusesWhatItCannotCarry keeps the stream gate as strict as the
// non-streaming one: a frame with no neutral equivalent fails instead of being
// dropped mid-stream.
func TestStreamRefusesWhatItCannotCarry(t *testing.T) {
	parser, err := NewStreamParser(gateway.ProtocolMessages)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"想"}}`,
		`{"type":"content_block_delta","index":9,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
		`{"type":"some_future_event"}`,
		`not json`,
	} {
		if _, err := parser.Parse([]byte(payload)); err == nil {
			t.Fatalf("frame must be refused: %s", payload)
		}
	}
	chat, err := NewStreamParser(gateway.ProtocolChat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chat.Parse([]byte(`{"choices":[{"delta":{}},{"delta":{}}]}`)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("several choices must be refused: %v", err)
	}
}

// TestStreamPairsWithoutATranslatorAreRefused pins the boundary: the two
// protocols with an event translator are the two that have one, and the others
// are refused rather than guessed at.
func TestStreamPairsWithoutATranslatorAreRefused(t *testing.T) {
	for _, p := range []gateway.Protocol{gateway.ProtocolResponses, gateway.ProtocolGemini} {
		if _, err := NewStreamParser(p); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("no parser for %s yet: %v", p, err)
		}
		if _, err := NewStreamWriter(p, StreamMeta{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("no writer for %s yet: %v", p, err)
		}
	}
}
