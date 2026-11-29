package convert

import (
	"encoding/json"
	"fmt"
)

// chatRequest mirrors the OpenAI chat request fields we convert.
type chatRequest struct {
	Model       string          `json:"model"`
	Messages    []chatMessage   `json:"messages"`
	Tools       []chatTool      `json:"tools,omitempty"`
	ToolChoice  json.RawMessage `json:"tool_choice,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature *float64        `json:"temperature,omitempty"`
	Stop        json.RawMessage `json:"stop,omitempty"`
	Stream      bool            `json:"stream,omitempty"`
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []chatToolCall  `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

// parseChat turns a chat body into the neutral request.
func parseChat(body []byte) (Request, error) {
	var in chatRequest
	if err := json.Unmarshal(body, &in); err != nil {
		return Request{}, fmt.Errorf("convert: chat request: %w", err)
	}
	r := Request{Model: in.Model, MaxTokens: in.MaxTokens, Temperature: in.Temperature, Stream: in.Stream}
	r.Stop = decodeStop(in.Stop)
	r.ToolChoice = decodeToolChoice(in.ToolChoice)
	for _, tool := range in.Tools {
		r.Tools = append(r.Tools, Tool{Name: tool.Function.Name, Description: tool.Function.Description, Schema: tool.Function.Parameters})
	}
	for _, m := range in.Messages {
		if m.Role == "system" {
			text := decodeChatText(m.Content)
			if r.System != "" {
				r.System += "\n\n"
			}
			r.System += text
			continue
		}
		msg := Message{Role: m.Role, ToolCallID: m.ToolCallID}
		msg.Parts = decodeChatParts(m.Content)
		for _, call := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Args: json.RawMessage(call.Function.Arguments)})
		}
		r.Messages = append(r.Messages, msg)
	}
	return r, nil
}

func decodeStop(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many
	}
	return nil
}

func decodeToolChoice(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return one
	}
	return ""
}

func decodeChatText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	parts := decodeChatParts(raw)
	out := ""
	for _, p := range parts {
		if p.Type == "text" {
			out += p.Text
		}
	}
	return out
}

func decodeChatParts(raw json.RawMessage) []Part {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return []Part{{Type: "text", Text: s}}
	}
	var arr []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	var parts []Part
	for _, item := range arr {
		switch item.Type {
		case "text":
			parts = append(parts, Part{Type: "text", Text: item.Text})
		case "image_url":
			parts = append(parts, Part{Type: "image", ImageURL: item.ImageURL.URL})
		}
	}
	return parts
}

// emitChat serializes the neutral request as a chat body.
func emitChat(r Request) ([]byte, error) {
	out := map[string]any{"model": r.Model}
	var msgs []map[string]any
	if r.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": r.System})
	}
	for _, m := range r.Messages {
		entry := map[string]any{"role": m.Role}
		entry["content"] = emitChatContent(m.Parts)
		if len(m.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(m.ToolCalls))
			for _, call := range m.ToolCalls {
				args := "{}"
				if len(call.Args) > 0 {
					args = string(call.Args)
				}
				calls = append(calls, map[string]any{
					"id": call.ID, "type": "function",
					"function": map[string]any{"name": call.Name, "arguments": args},
				})
			}
			entry["tool_calls"] = calls
		}
		if m.ToolCallID != "" {
			entry["tool_call_id"] = m.ToolCallID
		}
		msgs = append(msgs, entry)
	}
	out["messages"] = msgs
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			schema := tool.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": schema}})
		}
		out["tools"] = tools
	}
	if r.ToolChoice != "" {
		out["tool_choice"] = r.ToolChoice
	}
	if r.MaxTokens > 0 {
		out["max_tokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if len(r.Stop) > 0 {
		out["stop"] = r.Stop
	}
	if r.Stream {
		out["stream"] = true
	}
	return json.Marshal(out)
}

func emitChatContent(parts []Part) any {
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 && parts[0].Type == "text" {
		return parts[0].Text
	}
	arr := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			arr = append(arr, map[string]any{"type": "text", "text": p.Text})
		case "image":
			arr = append(arr, map[string]any{"type": "image_url", "image_url": map[string]any{"url": p.ImageURL}})
		}
	}
	return arr
}
