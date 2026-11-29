package convert

import (
	"encoding/json"
	"fmt"
)

// messagesRequest mirrors the Anthropic Messages request fields we convert.
type messagesRequest struct {
	Model       string            `json:"model"`
	System      string            `json:"system,omitempty"`
	Messages    []messagesMessage `json:"messages"`
	Tools       []messagesTool    `json:"tools,omitempty"`
	MaxTokens   int               `json:"max_tokens,omitempty"`
	Temperature *float64          `json:"temperature,omitempty"`
	Stop        []string          `json:"stop_sequences,omitempty"`
	Stream      bool              `json:"stream,omitempty"`
	Thinking    *struct {
		Type string `json:"type"`
	} `json:"thinking,omitempty"`
}

type messagesMessage struct {
	Role    string          `json:"role"`
	Content []messagesBlock `json:"content"`
}

type messagesBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Source    *struct {
		Type      string `json:"type"`
		URL       string `json:"url,omitempty"`
		MediaType string `json:"media_type,omitempty"`
		Data      string `json:"data,omitempty"`
	} `json:"source,omitempty"`
}

type messagesTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

func parseMessages(body []byte) (Request, error) {
	var in messagesRequest
	if err := json.Unmarshal(body, &in); err != nil {
		return Request{}, fmt.Errorf("convert: messages request: %w", err)
	}
	r := Request{Model: in.Model, System: in.System, MaxTokens: in.MaxTokens, Temperature: in.Temperature, Stop: in.Stop, Stream: in.Stream}
	if in.Thinking != nil {
		r.Reasoning = true
	}
	for _, tool := range in.Tools {
		r.Tools = append(r.Tools, Tool{Name: tool.Name, Description: tool.Description, Schema: tool.InputSchema})
	}
	for _, m := range in.Messages {
		msg := Message{Role: m.Role}
		for _, block := range m.Content {
			switch block.Type {
			case "text":
				msg.Parts = append(msg.Parts, Part{Type: "text", Text: block.Text})
			case "image":
				if block.Source != nil {
					msg.Parts = append(msg.Parts, Part{Type: "image", ImageURL: block.Source.URL})
				}
			case "tool_use":
				msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: block.ID, Name: block.Name, Args: block.Input})
			case "tool_result":
				msg.ToolCallID = block.ToolUseID
				msg.Parts = append(msg.Parts, Part{Type: "text", Text: block.Text})
			}
		}
		r.Messages = append(r.Messages, msg)
	}
	return r, nil
}

func emitMessages(r Request) ([]byte, error) {
	if r.MaxTokens <= 0 {
		return nil, fmt.Errorf("convert: messages requires max_tokens")
	}
	out := map[string]any{"model": r.Model, "max_tokens": r.MaxTokens}
	if r.System != "" {
		out["system"] = r.System
	}
	msgs := make([]map[string]any, 0, len(r.Messages))
	for _, m := range r.Messages {
		blocks := make([]map[string]any, 0, len(m.Parts)+len(m.ToolCalls))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				if m.Role == "tool" {
					blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": p.Text})
					continue
				}
				blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
			case "image":
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": p.ImageURL}})
			}
		}
		for _, call := range m.ToolCalls {
			input := call.Args
			if len(input) == 0 {
				input = json.RawMessage(`{}`)
			}
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": input})
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": ""})
		}
		msgs = append(msgs, map[string]any{"role": m.Role, "content": blocks})
	}
	out["messages"] = msgs
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			schema := tool.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": schema})
		}
		out["tools"] = tools
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if len(r.Stop) > 0 {
		out["stop_sequences"] = r.Stop
	}
	if r.Stream {
		out["stream"] = true
	}
	return json.Marshal(out)
}
