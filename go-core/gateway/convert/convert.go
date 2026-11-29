package convert

import (
	"encoding/json"
	"fmt"

	"agentisland.local/core/gateway"
)

// Convert rewrites a request body from one protocol to another. Same-protocol
// conversion is a byte-for-byte passthrough: no re-serialization, so unknown
// fields survive. Cross-protocol conversion is refused when the request uses
// a capability the target does not support.
func Convert(from, to gateway.Protocol, body []byte) ([]byte, error) {
	if from == to {
		return body, nil
	}
	req, err := ParseRequest(from, body)
	if err != nil {
		return nil, err
	}
	if err := req.CheckTarget(to); err != nil {
		return nil, err
	}
	return EmitRequest(to, req)
}

// ParseRequest decodes a body in the given protocol.
func ParseRequest(from gateway.Protocol, body []byte) (Request, error) {
	switch from {
	case gateway.ProtocolChat:
		return parseChat(body)
	case gateway.ProtocolMessages:
		return parseMessages(body)
	default:
		return Request{}, fmt.Errorf("%w: no request parser for %s", ErrUnsupported, from)
	}
}

// EmitRequest encodes the neutral request in the given protocol.
func EmitRequest(to gateway.Protocol, req Request) ([]byte, error) {
	switch to {
	case gateway.ProtocolChat:
		return emitChat(req)
	case gateway.ProtocolMessages:
		return emitMessages(req)
	default:
		return nil, fmt.Errorf("%w: no request emitter for %s", ErrUnsupported, to)
	}
}

// ConvertResponse rewrites a non-streaming reply between protocols.
func ConvertResponse(from, to gateway.Protocol, body []byte) ([]byte, error) {
	if from == to {
		return body, nil
	}
	resp, err := ParseResponse(from, body)
	if err != nil {
		return nil, err
	}
	return EmitResponse(to, resp)
}

// ParseResponse decodes a reply in the given protocol.
func ParseResponse(from gateway.Protocol, body []byte) (Response, error) {
	switch from {
	case gateway.ProtocolChat:
		return parseChatResponse(body)
	case gateway.ProtocolMessages:
		return parseMessagesResponse(body)
	default:
		return Response{}, fmt.Errorf("%w: no response parser for %s", ErrUnsupported, from)
	}
}

// EmitResponse encodes the neutral reply in the given protocol.
func EmitResponse(to gateway.Protocol, resp Response) ([]byte, error) {
	switch to {
	case gateway.ProtocolChat:
		return emitChatResponse(resp)
	case gateway.ProtocolMessages:
		return emitMessagesResponse(resp)
	default:
		return nil, fmt.Errorf("%w: no response emitter for %s", ErrUnsupported, to)
	}
}

func parseChatResponse(body []byte) (Response, error) {
	var in struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Response{}, fmt.Errorf("convert: chat response: %w", err)
	}
	out := Response{ID: in.ID, InputTokens: in.Usage.PromptTokens, OutputTokens: in.Usage.CompletionTokens}
	if len(in.Choices) > 0 {
		choice := in.Choices[0]
		if choice.Message.Content != "" {
			out.Parts = append(out.Parts, Part{Type: "text", Text: choice.Message.Content})
		}
		for _, call := range choice.Message.ToolCalls {
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Args: json.RawMessage(call.Function.Arguments)})
		}
		out.FinishReason = choice.FinishReason
	}
	return out, nil
}

func emitChatResponse(resp Response) ([]byte, error) {
	msg := map[string]any{"role": "assistant", "content": ""}
	var text string
	for _, p := range resp.Parts {
		if p.Type == "text" {
			text += p.Text
		}
	}
	msg["content"] = text
	if len(resp.ToolCalls) > 0 {
		calls := make([]map[string]any, 0, len(resp.ToolCalls))
		for _, call := range resp.ToolCalls {
			args := "{}"
			if len(call.Args) > 0 {
				args = string(call.Args)
			}
			calls = append(calls, map[string]any{"id": call.ID, "type": "function",
				"function": map[string]any{"name": call.Name, "arguments": args}})
		}
		msg["tool_calls"] = calls
	}
	finish := resp.FinishReason
	if finish == "" {
		finish = "stop"
	}
	out := map[string]any{
		"id": resp.ID, "object": "chat.completion", "model": "",
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish}},
		"usage": map[string]any{
			"prompt_tokens": resp.InputTokens, "completion_tokens": resp.OutputTokens,
			"total_tokens": resp.InputTokens + resp.OutputTokens},
	}
	return json.Marshal(out)
}

func parseMessagesResponse(body []byte) (Response, error) {
	var in struct {
		ID      string `json:"id"`
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Response{}, fmt.Errorf("convert: messages response: %w", err)
	}
	out := Response{ID: in.ID, FinishReason: in.StopReason, InputTokens: in.Usage.InputTokens, OutputTokens: in.Usage.OutputTokens}
	for _, block := range in.Content {
		switch block.Type {
		case "text":
			out.Parts = append(out.Parts, Part{Type: "text", Text: block.Text})
		case "tool_use":
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: block.ID, Name: block.Name, Args: block.Input})
		}
	}
	return out, nil
}

func emitMessagesResponse(resp Response) ([]byte, error) {
	blocks := make([]map[string]any, 0, len(resp.Parts)+len(resp.ToolCalls))
	for _, p := range resp.Parts {
		if p.Type == "text" {
			blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
		}
	}
	for _, call := range resp.ToolCalls {
		input := call.Args
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": input})
	}
	stop := resp.FinishReason
	if stop == "" {
		stop = "end_turn"
	}
	out := map[string]any{
		"id": resp.ID, "type": "message", "role": "assistant",
		"content": blocks, "stop_reason": stop,
		"usage": map[string]any{"input_tokens": resp.InputTokens, "output_tokens": resp.OutputTokens},
	}
	return json.Marshal(out)
}
