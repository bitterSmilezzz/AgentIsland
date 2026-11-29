package convert

import (
	"encoding/json"
	"fmt"
)

type messagesRequest struct {
	Model    string            `json:"model"`
	System   json.RawMessage   `json:"system"`
	Messages []messagesMessage `json:"messages"`
	Tools    []struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"input_schema"`
		Strict      *bool           `json:"strict"`
	} `json:"tools"`
	ToolChoice  json.RawMessage `json:"tool_choice"`
	MaxTokens   *int            `json:"max_tokens"`
	Temperature *float64        `json:"temperature"`
	Stop        []string        `json:"stop_sequences"`
	Stream      bool            `json:"stream"`
	Thinking    json.RawMessage `json:"thinking"`
	TopP        *float64        `json:"top_p"`
	TopK        *int            `json:"top_k"`
}

type messagesMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type messagesBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
	Source    struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source"`
}

func parseMessages(body []byte) (Request, error) {
	var in messagesRequest
	if err := decodeRequest(body, &in); err != nil {
		return Request{}, err
	}
	if in.Model == "" || in.Messages == nil || in.MaxTokens == nil || *in.MaxTokens < 1 {
		return Request{}, fmt.Errorf("convert: messages requires model, messages and a positive max_tokens")
	}
	if in.TopK != nil {
		return Request{}, unsupported("top_k sampling")
	}
	r := Request{Model: in.Model, MaxTokens: *in.MaxTokens, Temperature: in.Temperature, TopP: in.TopP, Stop: in.Stop,
		Stream: in.Stream, Reasoning: !isNull(in.Thinking)}
	if err := parseMessagesSystem(&r, in.System); err != nil {
		return Request{}, err
	}
	var err error
	r.ToolChoice, r.ToolChoiceName, r.ParallelToolCalls, err = parseMessagesToolChoice(in.ToolChoice)
	if err != nil {
		return Request{}, err
	}
	for _, spec := range in.Tools {
		if spec.Type != "" && spec.Type != "custom" {
			return Request{}, unsupported("server tool")
		}
		if spec.Name == "" || (!isNull(spec.InputSchema) && !object(spec.InputSchema)) {
			return Request{}, unsupported("invalid tool declaration")
		}
		r.Tools = append(r.Tools, Tool{Name: spec.Name, Description: spec.Description, Schema: spec.InputSchema, Strict: spec.Strict})
	}
	for _, m := range in.Messages {
		blocks, err := decodeMessagesBlocks(m.Content)
		if err != nil {
			return Request{}, err
		}
		if err := appendMessagesTurn(&r, m.Role, blocks); err != nil {
			return Request{}, err
		}
	}
	return r, nil
}

func parseMessagesSystem(r *Request, raw json.RawMessage) error {
	if isNull(raw) {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if len(r.Messages) != 0 {
			return unsupported("system instructions after conversation messages")
		}
		r.System = text
		return nil
	}
	var blocks []struct {
		Type         string          `json:"type"`
		Text         *string         `json:"text"`
		CacheControl json.RawMessage `json:"cache_control"`
	}
	if err := decodeRequest(raw, &blocks); err != nil {
		return err
	}
	parts := make([]Part, 0, len(blocks))
	for _, block := range blocks {
		if block.Type != "text" || block.Text == nil {
			return unsupported("system content block")
		}
		parts = append(parts, Part{Type: "text", Text: *block.Text})
	}
	return addSystem(r, parts)
}

func parseMessagesToolChoice(raw json.RawMessage) (string, string, *bool, error) {
	if isNull(raw) {
		return "", "", nil, nil
	}
	var choice struct {
		Type            string `json:"type"`
		Name            string `json:"name"`
		DisableParallel *bool  `json:"disable_parallel_tool_use"`
	}
	if err := decodeRequest(raw, &choice); err != nil {
		return "", "", nil, err
	}
	var parallel *bool
	if choice.DisableParallel != nil && *choice.DisableParallel {
		disabled := false
		parallel = &disabled
	}
	switch choice.Type {
	case "auto", "any", "none":
		if choice.Name != "" {
			return "", "", nil, unsupported("tool choice name")
		}
		if choice.Type == "any" {
			return "required", "", parallel, nil
		}
		return choice.Type, "", parallel, nil
	case "tool":
		if choice.Name == "" {
			return "", "", nil, unsupported("tool choice name")
		}
		return "function", choice.Name, parallel, nil
	}
	return "", "", nil, unsupported("tool choice")
}

func decodeMessagesBlocks(raw json.RawMessage) ([]messagesBlock, error) {
	if isNull(raw) {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []messagesBlock{{Type: "text", Text: text}}, nil
	}
	var blocks []messagesBlock
	if err := decodeRequest(raw, &blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

func appendMessagesTurn(r *Request, role string, blocks []messagesBlock) error {
	msg := Message{Role: role}
	toolResults := 0
	for _, block := range blocks {
		switch block.Type {
		case "text":
			msg.Parts = addText(msg.Parts, block.Text)
		case "image":
			url, err := messagesImageURL(block)
			if err != nil {
				return err
			}
			msg.Parts = append(msg.Parts, Part{Type: "image", ImageURL: url})
		case "tool_use":
			if role != "assistant" || block.ID == "" || block.Name == "" || !object(block.Input) {
				return unsupported("tool_use outside an assistant turn")
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: block.ID, Name: block.Name, Args: block.Input})
		case "tool_result":
			if role != "user" || block.ToolUseID == "" {
				return unsupported("tool_result placement")
			}
			text, resultErr := messagesResultText(block)
			if resultErr != nil {
				return resultErr
			}
			r.Messages = append(r.Messages, Message{Role: "tool", ToolCallID: block.ToolUseID,
				Parts: []Part{{Type: "text", Text: text}}, ToolError: block.IsError})
			toolResults++
		default:
			return unsupported("message content block")
		}
	}
	switch role {
	case "user":
		if msg.Parts == nil && toolResults == 0 {
			return unsupported("empty user turn")
		}
	case "assistant":
		if msg.Parts == nil && msg.ToolCalls == nil && toolResults == 0 {
			return unsupported("empty assistant turn")
		}
	default:
		return unsupported("messages role")
	}
	if toolResults > 0 {
		if msg.Parts != nil || msg.ToolCalls != nil {
			return unsupported("mixed tool_result and other content")
		}
		return nil
	}
	r.Messages = append(r.Messages, msg)
	return nil
}

// messagesResultText accepts a string or a single text block, the two shapes
// Anthropic documents for tool_result content.
func messagesResultText(block messagesBlock) (string, error) {
	var text string
	if json.Unmarshal(block.Content, &text) == nil {
		return text, nil
	}
	parts, err := decodeMessagesBlocks(block.Content)
	if err != nil {
		return "", err
	}
	if len(parts) != 1 || parts[0].Type != "text" {
		return "", unsupported("tool_result content")
	}
	return parts[0].Text, nil
}

func messagesImageURL(block messagesBlock) (string, error) {
	switch block.Source.Type {
	case "url":
		if block.Source.URL == "" || block.Source.Data != "" || block.Source.MediaType != "" {
			return "", unsupported("image source")
		}
		return block.Source.URL, nil
	case "base64":
		if block.Source.Data == "" || block.Source.MediaType == "" || block.Source.URL != "" {
			return "", unsupported("image source")
		}
		return "data:" + block.Source.MediaType + ";base64," + block.Source.Data, nil
	}
	return "", unsupported("image source")
}

func emitMessages(r Request) ([]byte, error) {
	if r.MaxTokens < 1 {
		return nil, fmt.Errorf("convert: messages requires a positive max_tokens")
	}
	out := map[string]any{"model": r.Model, "max_tokens": r.MaxTokens}
	if r.System != "" {
		out["system"] = r.System
	}
	msgs := make([]map[string]any, 0, len(r.Messages))
	pendingToolResults := make([]map[string]any, 0, 4)
	flushToolResults := func() {
		if len(pendingToolResults) > 0 {
			msgs = append(msgs, map[string]any{"role": "user", "content": pendingToolResults})
			pendingToolResults = pendingToolResults[:0]
		}
	}
	for _, m := range r.Messages {
		if m.Role == "tool" {
			text, err := textOutput(m.Parts)
			if err != nil {
				return nil, err
			}
			result := map[string]any{"type": "tool_result", "tool_use_id": m.ToolCallID,
				"content": []map[string]any{{"type": "text", "text": text}}}
			if m.ToolError {
				result["is_error"] = true
			}
			pendingToolResults = append(pendingToolResults, result)
			continue
		}
		flushToolResults()
		blocks := make([]map[string]any, 0, len(m.Parts)+len(m.ToolCalls))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
			case "image":
				if !isDataURL(p.ImageURL) {
					return nil, unsupported("image URL for messages")
				}
				media, data, ok := splitDataURL(p.ImageURL)
				if !ok {
					return nil, unsupported("image data URL")
				}
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": media, "data": data}})
			}
		}
		for _, call := range m.ToolCalls {
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": call.Args})
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": ""})
		}
		msgs = append(msgs, map[string]any{"role": m.Role, "content": blocks})
	}
	flushToolResults()
	out["messages"] = msgs
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			entry := map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": toolSchema(tool)}
			if tool.Strict != nil {
				entry["strict"] = *tool.Strict
			}
			tools = append(tools, entry)
		}
		out["tools"] = tools
	}
	if r.ToolChoice != "" {
		choice := map[string]any{"type": r.ToolChoice}
		if r.ToolChoice == "required" {
			choice["type"] = "any"
		}
		if r.ToolChoice == "function" {
			choice = map[string]any{"type": "tool", "name": r.ToolChoiceName}
		}
		if r.ParallelToolCalls != nil && !*r.ParallelToolCalls {
			choice["disable_parallel_tool_use"] = true
		}
		out["tool_choice"] = choice
	} else if r.ParallelToolCalls != nil && !*r.ParallelToolCalls {
		out["tool_choice"] = map[string]any{"type": "auto", "disable_parallel_tool_use": true}
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if r.TopP != nil {
		out["top_p"] = *r.TopP
	}
	if len(r.Stop) > 0 {
		out["stop_sequences"] = r.Stop
	}
	if r.Stream {
		out["stream"] = true
	}
	return json.Marshal(out)
}

func isDataURL(raw string) bool { return len(raw) > 13 && raw[:5] == "data:" }

func splitDataURL(raw string) (string, string, bool) {
	const marker = ";base64,"
	at := indexOf(raw, marker)
	if at < 5 {
		return "", "", false
	}
	media, data := raw[5:at], raw[at+len(marker):]
	if media == "" || data == "" {
		return "", "", false
	}
	return media, data, true
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func parseMessagesResponse(body []byte) (Response, error) {
	var in struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Type       string          `json:"type"`
		Role       string          `json:"role"`
		Content    []messagesBlock `json:"content"`
		StopReason string          `json:"stop_reason"`
		Usage      *struct {
			Input      *int `json:"input_tokens"`
			Output     *int `json:"output_tokens"`
			CacheRead  int  `json:"cache_read_input_tokens"`
			CacheWrite int  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &in) != nil || in.ID == "" || in.StopReason == "" || (in.Role != "" && in.Role != "assistant") {
		return Response{}, fmt.Errorf("convert: invalid messages response envelope")
	}
	resp := Response{ID: in.ID, Model: in.Model}
	finish, err := parseMessagesStop(in.StopReason)
	if err != nil {
		return Response{}, err
	}
	resp.FinishReason = finish
	for _, block := range in.Content {
		switch block.Type {
		case "text":
			resp.Parts = append(resp.Parts, Part{Type: "text", Text: block.Text})
		case "tool_use":
			call := ToolCall{ID: block.ID, Name: block.Name, Args: block.Input}
			if !validCall(call) {
				return Response{}, unsupported("invalid tool_use output")
			}
			resp.ToolCalls = append(resp.ToolCalls, call)
		case "thinking", "redacted_thinking":
			return Response{}, unsupported("thinking output")
		default:
			return Response{}, unsupported("messages content block")
		}
	}
	if in.Usage != nil {
		if in.Usage.Input == nil || in.Usage.Output == nil {
			return Response{}, unsupported("messages usage shape")
		}
		total := *in.Usage.Input + in.Usage.CacheRead + in.Usage.CacheWrite
		if err := resp.setUsage(&total, in.Usage.Output, nil); err != nil {
			return Response{}, err
		}
		resp.CachedInputTokens, resp.CacheWriteInputTokens = in.Usage.CacheRead, in.Usage.CacheWrite
	}
	return resp, nil
}

func emitMessagesResponse(r Response) ([]byte, error) {
	if !r.UsageKnown {
		return nil, unsupported("messages response requires usage")
	}
	blocks := make([]map[string]any, 0, len(r.Parts)+len(r.ToolCalls))
	for _, p := range r.Parts {
		if p.Type != "text" {
			return nil, unsupported("non-text messages output")
		}
		blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
	}
	for _, call := range r.ToolCalls {
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": call.Args})
	}
	stop, err := emitMessagesStop(r.FinishReason)
	if err != nil {
		return nil, err
	}
	input := r.InputTokens - r.CachedInputTokens - r.CacheWriteInputTokens
	if input < 0 {
		return nil, fmt.Errorf("convert: inconsistent token usage")
	}
	usage := map[string]any{"input_tokens": input, "output_tokens": r.OutputTokens}
	if r.CachedInputTokens != 0 {
		usage["cache_read_input_tokens"] = r.CachedInputTokens
	}
	if r.CacheWriteInputTokens != 0 {
		usage["cache_creation_input_tokens"] = r.CacheWriteInputTokens
	}
	return json.Marshal(map[string]any{
		"id": r.ID, "type": "message", "role": "assistant", "model": r.Model,
		"content": blocks, "stop_reason": stop, "stop_sequence": nil, "usage": usage,
	})
}

// parseMessagesStop and emitMessagesStop are the single place the Messages
// stop_reason vocabulary is mapped, shared by the non-streaming adapter and the
// stream writer so the two can never drift apart.
func parseMessagesStop(raw string) (string, error) {
	switch raw {
	case "end_turn":
		return finishStop, nil
	case "max_tokens":
		return finishLength, nil
	case "tool_use":
		return finishTool, nil
	case "stop_sequence":
		return finishSequence, nil
	}
	return "", unsupported("messages stop reason")
}

func emitMessagesStop(finish string) (string, error) {
	switch finish {
	case finishStop, finishSequence:
		return "end_turn", nil
	case finishLength:
		return "max_tokens", nil
	case finishTool:
		return "tool_use", nil
	}
	return "", unsupported("finish reason for messages")
}
