package convert

import (
	"encoding/json"
	"fmt"
	"strings"
)

type responsesRequest struct {
	Model              string          `json:"model"`
	Input              json.RawMessage `json:"input"`
	Instructions       json.RawMessage `json:"instructions"`
	MaxOutputTokens    *int            `json:"max_output_tokens"`
	Temperature        *float64        `json:"temperature"`
	TopP               *float64        `json:"top_p"`
	Stream             bool            `json:"stream"`
	Store              *bool           `json:"store"`
	PreviousResponseID string          `json:"previous_response_id"`
	Tools              []struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      *bool           `json:"strict"`
	} `json:"tools"`
	ToolChoice        json.RawMessage `json:"tool_choice"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls"`
	Reasoning         json.RawMessage `json:"reasoning"`
	Text              json.RawMessage `json:"text"`
	Conversation      json.RawMessage `json:"conversation"`
}

func parseResponses(body []byte) (Request, error) {
	var in responsesRequest
	if err := decodeRequest(body, &in); err != nil {
		return Request{}, err
	}
	if in.Model == "" || isNull(in.Input) || in.ExtensionsUsed() {
		return Request{}, unsupported("responses request shape")
	}
	if in.MaxOutputTokens != nil && *in.MaxOutputTokens < 0 {
		return Request{}, fmt.Errorf("convert: invalid max_output_tokens")
	}
	r := Request{Model: in.Model, Temperature: in.Temperature, TopP: in.TopP, Stream: in.Stream}
	if in.MaxOutputTokens != nil {
		r.MaxTokens = *in.MaxOutputTokens
	}
	if !isNull(in.Instructions) {
		if in.PreviousResponseID != "" {
			return Request{}, unsupported("instructions with previous response")
		}
		var text string
		if json.Unmarshal(in.Instructions, &text) != nil {
			return Request{}, unsupported("instruction content")
		}
		r.System = text
	}
	if !isNull(in.Reasoning) {
		var settings map[string]json.RawMessage
		if json.Unmarshal(in.Reasoning, &settings) != nil {
			return Request{}, unsupported("reasoning settings")
		}
		for k := range settings {
			if k != "effort" {
				return Request{}, unsupported("reasoning settings")
			}
		}
		r.Reasoning = true
	}
	var err error
	r.ToolChoice, r.ToolChoiceName, err = parseFunctionChoice(in.ToolChoice, false)
	if err != nil {
		return Request{}, err
	}
	r.ParallelToolCalls = in.ParallelToolCalls
	for _, tool := range in.Tools {
		if tool.Type != "function" || tool.Name == "" || (!isNull(tool.Parameters) && !object(tool.Parameters)) {
			return Request{}, unsupported("responses tool declaration")
		}
		r.Tools = append(r.Tools, Tool{Name: tool.Name, Description: tool.Description, Schema: tool.Parameters, Strict: tool.Strict})
	}
	if err := parseResponsesInput(&r, in.Input); err != nil {
		return Request{}, err
	}
	return r, nil
}

func (in responsesRequest) ExtensionsUsed() bool {
	return in.PreviousResponseID != "" || !isNull(in.Text) || !isNull(in.Conversation) ||
		(in.Store != nil && *in.Store)
}

func parseResponsesInput(r *Request, raw json.RawMessage) error {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		r.Messages = append(r.Messages, Message{Role: "user", Parts: []Part{{Type: "text", Text: text}}})
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return unsupported("responses input items")
	}
	for _, item := range items {
		var base struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(item, &base) != nil {
			return unsupported("responses input item")
		}
		switch base.Type {
		case "", "message":
			if err := appendResponsesMessage(r, base.Role, base.Content); err != nil {
				return err
			}
		case "reasoning":
			return unsupported("reasoning input items")
		case "function_call":
			var call struct {
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(item, &call) != nil || call.CallID == "" || call.Name == "" || !object(json.RawMessage(call.Arguments)) {
				return unsupported("function call item")
			}
			if err := appendResponsesCall(r, responsesCall{CallID: call.CallID, Name: call.Name, Arguments: call.Arguments}); err != nil {
				return err
			}
		case "function_call_output":
			var output struct {
				CallID string          `json:"call_id"`
				Output json.RawMessage `json:"output"`
			}
			if json.Unmarshal(item, &output) != nil || output.CallID == "" {
				return unsupported("function call output item")
			}
			text, err := responsesOutputText(output.Output)
			if err != nil {
				return err
			}
			r.Messages = append(r.Messages, Message{Role: "tool", ToolCallID: output.CallID, Parts: []Part{{Type: "text", Text: text}}})
		default:
			return unsupported("responses input item type")
		}
	}
	return nil
}

func appendResponsesMessage(r *Request, role string, raw json.RawMessage) error {
	parts, err := decodeResponsesContent(raw)
	if err != nil {
		return err
	}
	switch role {
	case "developer", "system":
		return addSystem(r, parts)
	case "user":
		if len(parts) == 0 {
			return unsupported("empty responses user message")
		}
		r.Messages = append(r.Messages, Message{Role: "user", Parts: parts})
	case "assistant":
		if len(r.Messages) == 0 {
			return unsupported("assistant input without a user turn")
		}
		r.Messages = append(r.Messages, Message{Role: "assistant", Parts: parts})
	default:
		return unsupported("responses input role")
	}
	return nil
}

func appendResponsesCall(r *Request, call responsesCall) error {
	if len(r.Messages) == 0 || r.Messages[len(r.Messages)-1].Role != "assistant" {
		return unsupported("function call without an assistant message")
	}
	tool := ToolCall{ID: call.CallID, Name: call.Name, Args: json.RawMessage(call.Arguments)}
	if !validCall(tool) {
		return unsupported("invalid function call item")
	}
	last := &r.Messages[len(r.Messages)-1]
	for _, existing := range last.ToolCalls {
		if existing.ID == tool.ID {
			return unsupported("duplicate function call")
		}
	}
	last.ToolCalls = append(last.ToolCalls, tool)
	return nil
}

type responsesCall struct {
	CallID    string
	Name      string
	Arguments string
}

func decodeResponsesContent(raw json.RawMessage) ([]Part, error) {
	if isNull(raw) {
		return nil, unsupported("empty responses content")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return addText(nil, text), nil
	}
	var items []struct {
		Type     string  `json:"type"`
		Text     *string `json:"text"`
		ImageURL string  `json:"image_url"`
		Detail   string  `json:"detail"`
		FileID   string  `json:"file_id"`
	}
	if err := decodeRequest(raw, &items); err != nil {
		return nil, err
	}
	parts := make([]Part, 0, len(items))
	for _, item := range items {
		switch {
		case item.Type == "input_text" && item.Text != nil && item.ImageURL == "":
			parts = addText(parts, *item.Text)
		case item.Type == "input_image" && item.Text == nil && item.ImageURL != "" && item.FileID == "" && (item.Detail == "" || item.Detail == "auto"):
			parts = append(parts, Part{Type: "image", ImageURL: item.ImageURL})
		default:
			return nil, unsupported("responses content part")
		}
	}
	return parts, nil
}

func responsesOutputText(raw json.RawMessage) (string, error) {
	if isNull(raw) {
		return "", unsupported("empty function output")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var items []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if err := decodeRequest(raw, &items); err != nil {
		return "", err
	}
	var out strings.Builder
	for _, item := range items {
		if item.Type != "input_text" {
			return "", unsupported("function output content")
		}
		if item.Text != nil {
			out.WriteString(*item.Text)
		}
	}
	return out.String(), nil
}

func emitResponses(r Request) ([]byte, error) {
	if r.MaxTokens < 0 {
		return nil, fmt.Errorf("convert: invalid max_output_tokens")
	}
	if r.ParallelToolCalls != nil && !*r.ParallelToolCalls {
		return nil, unsupported("disabled parallel tool calls")
	}
	out := map[string]any{"model": r.Model}
	if r.System != "" {
		out["instructions"] = r.System
	}
	input := make([]map[string]any, 0, len(r.Messages))
	for i := 0; i < len(r.Messages); i++ {
		m := r.Messages[i]
		if m.Role == "tool" {
			return nil, unsupported("tool output outside a function call turn")
		}
		entry := map[string]any{"type": "message", "role": m.Role, "content": emitResponsesContent(m.Parts)}
		input = append(input, entry)
		for _, call := range m.ToolCalls {
			if m.Role != "assistant" {
				return nil, unsupported("function call outside an assistant turn")
			}
			input = append(input, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(call.Args)})
		}
		for i+1 < len(r.Messages) && r.Messages[i+1].Role == "tool" {
			i++
			text, err := textOutput(r.Messages[i].Parts)
			if err != nil {
				return nil, err
			}
			if len(m.ToolCalls) == 0 {
				return nil, unsupported("tool output without a preceding function call")
			}
			found := false
			for _, call := range m.ToolCalls {
				if call.ID == r.Messages[i].ToolCallID {
					found = true
				}
			}
			if !found {
				return nil, unsupported("tool output without a matching function call")
			}
			input = append(input, map[string]any{"type": "function_call_output", "call_id": r.Messages[i].ToolCallID, "output": text})
		}
	}
	out["input"] = input
	if r.MaxTokens > 0 {
		out["max_output_tokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if r.TopP != nil {
		out["top_p"] = *r.TopP
	}
	if len(r.Stop) > 0 {
		return nil, unsupported("stop sequences for responses")
	}
	if r.Stream {
		out["stream"] = true
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			entry := map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": toolSchema(tool)}
			if tool.Strict != nil {
				entry["strict"] = *tool.Strict
			}
			tools = append(tools, entry)
		}
		out["tools"] = tools
	}
	if r.ToolChoice != "" {
		out["tool_choice"] = functionChoice(r, false)
	}
	return json.Marshal(out)
}

func emitResponsesContent(parts []Part) any {
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 && parts[0].Type == "text" {
		return parts[0].Text
	}
	items := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "text":
			items = append(items, map[string]any{"type": "input_text", "text": p.Text})
		case "image":
			items = append(items, map[string]any{"type": "input_image", "image_url": p.ImageURL})
		}
	}
	return items
}

type promptDetails struct {
	Cached int `json:"cached_tokens"`
	Audio  int `json:"audio_tokens"`
}

type outputDetails struct {
	Reasoning          int `json:"reasoning_tokens"`
	Audio              int `json:"audio_tokens"`
	AcceptedPrediction int `json:"accepted_prediction_tokens"`
	RejectedPrediction int `json:"rejected_prediction_tokens"`
}

func (d outputDetails) hasExtra() bool {
	return d.Audio != 0 || d.AcceptedPrediction != 0 || d.RejectedPrediction != 0
}

func (r *Response) setUsage(prompt, completion, total *int) error {
	if prompt == nil || completion == nil {
		return unsupported("usage shape")
	}
	if total != nil && *total != *prompt+*completion {
		return fmt.Errorf("convert: inconsistent token usage")
	}
	r.UsageKnown, r.InputTokens, r.OutputTokens = true, *prompt, *completion
	return nil
}

func parseResponsesResponse(body []byte) (Response, error) {
	var in struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Created    int64           `json:"created_at"`
		Status     string          `json:"status"`
		Error      json.RawMessage `json:"error"`
		Incomplete json.RawMessage `json:"incomplete_details"`
		Output     []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"output"`
		Usage *responsesUsage `json:"usage"`
	}
	if json.Unmarshal(body, &in) != nil || in.ID == "" || in.Status == "" || in.Output == nil {
		return Response{}, fmt.Errorf("convert: invalid responses envelope")
	}
	if !isNull(in.Error) {
		return Response{}, unsupported("responses error payload")
	}
	resp := Response{ID: in.ID, Model: in.Model, CreatedAt: in.Created}
	switch in.Status {
	case "completed":
		resp.FinishReason = finishStop
	case "incomplete":
		resp.FinishReason = finishLength
	default:
		return Response{}, unsupported("responses status")
	}
	for _, item := range in.Output {
		switch item.Type {
		case "message":
			if item.Role != "assistant" {
				return Response{}, unsupported("responses output role")
			}
			for _, block := range item.Content {
				if block.Type != "output_text" {
					return Response{}, unsupported("responses output content")
				}
				resp.Parts = append(resp.Parts, Part{Type: "text", Text: block.Text})
			}
		case "function_call":
			call := ToolCall{ID: item.CallID, Name: item.Name, Args: json.RawMessage(item.Arguments)}
			if !validCall(call) {
				return Response{}, unsupported("invalid function call output")
			}
			resp.ToolCalls = append(resp.ToolCalls, call)
			resp.FinishReason = finishTool
		case "reasoning":
			return Response{}, unsupported("reasoning output")
		default:
			return Response{}, unsupported("responses output item")
		}
	}
	if in.Usage != nil {
		if err := resp.setUsage(in.Usage.Input, in.Usage.Output, in.Usage.Total); err != nil {
			return Response{}, err
		}
		resp.CachedInputTokens = in.Usage.InputDetails.Cached
		resp.ReasoningTokens = in.Usage.OutputDetails.Reasoning
		if in.Usage.InputDetails.Audio != 0 || in.Usage.InputDetails.CacheWrite != 0 || in.Usage.OutputDetails.hasExtra() {
			return Response{}, unsupported("responses usage details")
		}
	}
	return resp, nil
}

type responsesUsage struct {
	Input        *int `json:"input_tokens"`
	Output       *int `json:"output_tokens"`
	Total        *int `json:"total_tokens"`
	InputDetails struct {
		Cached     int `json:"cached_tokens"`
		CacheWrite int `json:"cache_write_tokens"`
		Audio      int `json:"audio_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails outputDetails `json:"output_tokens_details"`
}

func emitResponsesResponse(r Response) ([]byte, error) {
	if !r.UsageKnown {
		return nil, unsupported("responses response requires usage")
	}
	status := "completed"
	var incomplete any
	switch r.FinishReason {
	case finishStop, finishTool:
	case finishLength, finishSequence:
		status = "incomplete"
		incomplete = map[string]any{"reason": "max_output_tokens"}
	case finishFilter:
		return nil, unsupported("content filter finish for responses")
	default:
		return nil, unsupported("finish reason for responses")
	}
	output := make([]map[string]any, 0, 2)
	if len(r.Parts) > 0 {
		content := make([]map[string]any, 0, len(r.Parts))
		for _, p := range r.Parts {
			if p.Type != "text" {
				return nil, unsupported("non-text responses output")
			}
			content = append(content, map[string]any{"type": "output_text", "text": p.Text, "annotations": []any{}})
		}
		output = append(output, map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": content})
	}
	for _, call := range r.ToolCalls {
		output = append(output, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name,
			"arguments": string(call.Args), "status": "completed"})
	}
	usage := map[string]any{"input_tokens": r.InputTokens, "output_tokens": r.OutputTokens,
		"total_tokens": r.InputTokens + r.OutputTokens}
	details := map[string]any{}
	if r.CachedInputTokens != 0 {
		details["cached_tokens"] = r.CachedInputTokens
	}
	if r.CacheWriteInputTokens != 0 {
		details["cache_write_tokens"] = r.CacheWriteInputTokens
	}
	if len(details) > 0 {
		usage["input_tokens_details"] = details
	}
	if r.ReasoningTokens != 0 {
		usage["output_tokens_details"] = map[string]int{"reasoning_tokens": r.ReasoningTokens}
	}
	return json.Marshal(map[string]any{
		"id": r.ID, "object": "response", "model": r.Model, "created_at": r.CreatedAt,
		"status": status, "error": nil, "incomplete_details": incomplete, "output": output, "usage": usage,
	})
}
