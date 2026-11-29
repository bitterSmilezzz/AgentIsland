package convert

import (
	"encoding/json"
	"fmt"
)

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []struct {
		Type     string       `json:"type"`
		Function functionSpec `json:"function"`
	} `json:"tools"`
	ToolChoice          json.RawMessage `json:"tool_choice"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls"`
	MaxTokens           int             `json:"max_tokens"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	Temperature         *float64        `json:"temperature"`
	TopP                *float64        `json:"top_p"`
	Stop                json.RawMessage `json:"stop"`
	Stream              bool            `json:"stream"`
	ReasoningEffort     *string         `json:"reasoning_effort"`
	N                   *int            `json:"n"`
	Store               bool            `json:"store"`
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []chatToolCall  `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Refusal    string          `json:"refusal"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type functionSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      *bool           `json:"strict"`
}

func (f functionSpec) tool() (Tool, error) {
	if f.Name == "" || (!isNull(f.Parameters) && !object(f.Parameters)) {
		return Tool{}, unsupported("invalid function declaration")
	}
	return Tool{Name: f.Name, Description: f.Description, Schema: f.Parameters, Strict: f.Strict}, nil
}

func parseChat(body []byte) (Request, error) {
	var in chatRequest
	if err := decodeRequest(body, &in); err != nil {
		return Request{}, err
	}
	if in.Store || (in.N != nil && *in.N != 1) {
		return Request{}, unsupported("stored chats or multiple choices")
	}
	if in.Model == "" || in.Messages == nil || in.MaxTokens < 0 || in.MaxCompletionTokens < 0 || (in.MaxTokens > 0 && in.MaxCompletionTokens > 0) {
		return Request{}, fmt.Errorf("convert: invalid chat request envelope")
	}
	r := Request{Model: in.Model, MaxTokens: max(in.MaxTokens, in.MaxCompletionTokens), Temperature: in.Temperature, TopP: in.TopP,
		Stream: in.Stream, Reasoning: in.ReasoningEffort != nil}
	if in.ParallelToolCalls != nil && !*in.ParallelToolCalls {
		r.ParallelToolCalls = in.ParallelToolCalls
	}
	if !isNull(in.Stop) {
		var one string
		if json.Unmarshal(in.Stop, &one) == nil {
			r.Stop = []string{one}
		} else if json.Unmarshal(in.Stop, &r.Stop) != nil {
			return Request{}, unsupported("stop sequences")
		}
	}
	var err error
	r.ToolChoice, r.ToolChoiceName, err = parseFunctionChoice(in.ToolChoice, true)
	if err != nil {
		return Request{}, err
	}
	for _, spec := range in.Tools {
		if spec.Type != "function" {
			return Request{}, unsupported("non-function tool")
		}
		tool, err := spec.Function.tool()
		if err != nil {
			return Request{}, err
		}
		r.Tools = append(r.Tools, tool)
	}
	for _, m := range in.Messages {
		parts, err := decodeChatParts(m.Content)
		if err != nil {
			return Request{}, err
		}
		if m.Refusal != "" {
			return Request{}, unsupported("assistant refusal history")
		}
		switch m.Role {
		case "system", "developer":
			if len(m.ToolCalls) != 0 || m.ToolCallID != "" {
				return Request{}, unsupported("tool fields in system instructions")
			}
			if err := addSystem(&r, parts); err != nil {
				return Request{}, err
			}
			continue
		case "user", "assistant", "tool":
		default:
			return Request{}, unsupported("chat message role")
		}
		msg := Message{Role: m.Role, Parts: parts, ToolCallID: m.ToolCallID}
		if (m.Role == "tool") != (m.ToolCallID != "") || (m.Role != "assistant" && len(m.ToolCalls) != 0) {
			return Request{}, unsupported("tool call or result in the wrong role")
		}
		for _, c := range m.ToolCalls {
			call, err := c.call()
			if err != nil {
				return Request{}, err
			}
			msg.ToolCalls = append(msg.ToolCalls, call)
		}
		r.Messages = append(r.Messages, msg)
	}
	return r, nil
}

func parseFunctionChoice(raw json.RawMessage, nested bool) (string, string, error) {
	if isNull(raw) {
		return "", "", nil
	}
	var choice string
	if json.Unmarshal(raw, &choice) == nil {
		switch choice {
		case "auto", "required", "none":
			return choice, "", nil
		}
		return "", "", unsupported("tool choice")
	}
	var obj struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := decodeRequest(raw, &obj); err == nil && obj.Type == "function" {
		if nested && obj.Name == "" && obj.Function != nil && obj.Function.Name != "" {
			return "function", obj.Function.Name, nil
		}
		if !nested && obj.Name != "" && obj.Function == nil {
			return "function", obj.Name, nil
		}
	}
	return "", "", unsupported("named tool choice")
}

func functionChoice(r Request, nested bool) any {
	if r.ToolChoice != "function" {
		return r.ToolChoice
	}
	if nested {
		return map[string]any{"type": "function", "function": map[string]any{"name": r.ToolChoiceName}}
	}
	return map[string]any{"type": "function", "name": r.ToolChoiceName}
}

func decodeChatParts(raw json.RawMessage) ([]Part, error) {
	if isNull(raw) {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return addText(nil, text), nil
	}
	var arr []struct {
		Type  string  `json:"type"`
		Text  *string `json:"text"`
		Image *struct {
			URL    string `json:"url"`
			Detail string `json:"detail"`
		} `json:"image_url"`
	}
	if err := decodeRequest(raw, &arr); err != nil {
		return nil, err
	}
	parts := make([]Part, 0, len(arr))
	for _, item := range arr {
		switch {
		case item.Type == "text" && item.Text != nil && item.Image == nil:
			parts = addText(parts, *item.Text)
		case item.Type == "image_url" && item.Image != nil && item.Image.URL != "" && item.Text == nil && (item.Image.Detail == "" || item.Image.Detail == "auto"):
			parts = append(parts, Part{Type: "image", ImageURL: item.Image.URL})
		default:
			return nil, unsupported("chat content part")
		}
	}
	return parts, nil
}

func (c chatToolCall) call() (ToolCall, error) {
	call := ToolCall{ID: c.ID, Name: c.Function.Name, Args: json.RawMessage(c.Function.Arguments)}
	if c.Type != "function" || !validCall(call) {
		return ToolCall{}, unsupported("invalid function call")
	}
	return call, nil
}

func emitChat(r Request) ([]byte, error) {
	out := map[string]any{"model": r.Model}
	msgs := make([]map[string]any, 0, len(r.Messages)+1)
	if r.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": r.System})
	}
	for _, m := range r.Messages {
		entry := map[string]any{"role": m.Role}
		if m.Role == "tool" {
			text, err := textOutput(m.Parts)
			if err != nil {
				return nil, err
			}
			entry["tool_call_id"], entry["content"] = m.ToolCallID, text
		} else {
			entry["content"] = emitChatContent(m.Parts)
		}
		if len(m.ToolCalls) > 0 {
			entry["tool_calls"] = emitChatCalls(m.ToolCalls)
		}
		msgs = append(msgs, entry)
	}
	out["messages"] = msgs
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			fn := map[string]any{"name": tool.Name, "description": tool.Description, "parameters": toolSchema(tool)}
			if tool.Strict != nil {
				fn["strict"] = *tool.Strict
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		out["tools"] = tools
	}
	if r.ToolChoice != "" {
		out["tool_choice"] = functionChoice(r, true)
	}
	if r.ParallelToolCalls != nil {
		out["parallel_tool_calls"] = *r.ParallelToolCalls
	}
	if r.MaxTokens > 0 {
		out["max_tokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if r.TopP != nil {
		out["top_p"] = *r.TopP
	}
	if len(r.Stop) > 0 {
		out["stop"] = r.Stop
	}
	if r.Stream {
		out["stream"] = true
	}
	return json.Marshal(out)
}

func emitChatCalls(calls []ToolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		out = append(out, map[string]any{"type": "function", "id": call.ID,
			"function": map[string]any{"name": call.Name, "arguments": string(call.Args)}})
	}
	return out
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

type chatUsage struct {
	Prompt            *int          `json:"prompt_tokens"`
	Completion        *int          `json:"completion_tokens"`
	Total             *int          `json:"total_tokens"`
	PromptDetails     promptDetails `json:"prompt_tokens_details"`
	CompletionDetails outputDetails `json:"completion_tokens_details"`
}

func parseChatResponse(body []byte) (Response, error) {
	var in struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Created int64  `json:"created"`
		Choices []struct {
			Message *chatMessage `json:"message"`
			Finish  string       `json:"finish_reason"`
		} `json:"choices"`
		Usage *chatUsage `json:"usage"`
	}
	if json.Unmarshal(body, &in) != nil || in.ID == "" || len(in.Choices) != 1 || in.Choices[0].Message == nil {
		return Response{}, fmt.Errorf("convert: invalid chat response envelope")
	}
	choice := in.Choices[0]
	finish, finishErr := parseChatFinish(choice.Finish)
	if finishErr != nil {
		return Response{}, finishErr
	}
	m := choice.Message
	if m.Refusal != "" || (m.Role != "" && m.Role != "assistant") {
		return Response{}, unsupported("chat response message")
	}
	resp := Response{ID: in.ID, Model: in.Model, CreatedAt: in.Created, FinishReason: finish}
	parts, decodeErr := decodeChatParts(m.Content)
	if decodeErr != nil {
		return Response{}, decodeErr
	}
	resp.Parts = parts
	for _, c := range m.ToolCalls {
		call, err := c.call()
		if err != nil {
			return Response{}, err
		}
		resp.ToolCalls = append(resp.ToolCalls, call)
	}
	if in.Usage != nil {
		if err := resp.setUsage(in.Usage.Prompt, in.Usage.Completion, in.Usage.Total); err != nil {
			return Response{}, err
		}
		resp.CachedInputTokens = in.Usage.PromptDetails.Cached
		resp.ReasoningTokens = in.Usage.CompletionDetails.Reasoning
		if in.Usage.PromptDetails.Audio != 0 || in.Usage.CompletionDetails.hasExtra() {
			return Response{}, unsupported("chat usage details")
		}
	}
	return resp, nil
}

func parseChatFinish(raw string) (string, error) {
	switch raw {
	case "stop":
		return finishStop, nil
	case "length":
		return finishLength, nil
	case "tool_calls", "function_call":
		return finishTool, nil
	case "content_filter":
		return finishFilter, nil
	}
	return "", unsupported("chat finish reason")
}
func emitChatFinish(finish string) (string, error) {
	switch finish {
	case finishStop:
		return "stop", nil
	case finishLength:
		return "length", nil
	case finishTool:
		return "tool_calls", nil
	case finishFilter:
		return "content_filter", nil
	}
	return "", unsupported("finish reason for chat")
}

func emitChatResponse(r Response) ([]byte, error) {
	finish, finishErr := emitChatFinish(r.FinishReason)
	if finishErr != nil {
		return nil, finishErr
	}
	text, textErr := textOutput(r.Parts)
	if textErr != nil {
		return nil, textErr
	}
	msg := map[string]any{"role": "assistant", "content": text}
	if len(r.ToolCalls) > 0 {
		msg["tool_calls"] = emitChatCalls(r.ToolCalls)
	}
	out := map[string]any{"id": r.ID, "object": "chat.completion", "model": r.Model, "created": r.CreatedAt,
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish}}}
	if r.UsageKnown {
		// Chat has no cache-write counter. The tokens stay inside prompt_tokens,
		// so totals remain correct and only the split is unavailable.
		usage := map[string]any{"prompt_tokens": r.InputTokens, "completion_tokens": r.OutputTokens,
			"total_tokens": r.InputTokens + r.OutputTokens}
		if r.CachedInputTokens != 0 {
			usage["prompt_tokens_details"] = map[string]int{"cached_tokens": r.CachedInputTokens}
		}
		if r.ReasoningTokens != 0 {
			usage["completion_tokens_details"] = map[string]int{"reasoning_tokens": r.ReasoningTokens}
		}
		out["usage"] = usage
	}
	return json.Marshal(out)
}
