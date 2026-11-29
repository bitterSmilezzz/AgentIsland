package convert

import (
	"encoding/json"
	"fmt"
)

// Gemini differs from the other three protocols in three ways that decide the
// shape of this adapter:
//
//   - The model and the streaming mode live in the URL path, not the body
//     (models/{model}:generateContent, models/{model}:streamGenerateContent).
//     They arrive in Facts and are never written back into the body, so a
//     caller that emits Gemini has to put them in the URL itself.
//   - Function responses travel in a user turn. Calls with provider IDs use
//     those IDs. Older responses without them use names and synthesized IDs.
//   - thoughtsTokenCount is counted outside candidatesTokenCount but inside
//     totalTokenCount, so the neutral output count has to add it back in.
//
// The adapter keeps the same no-silent-loss rule as the other three: a part or
// field with no neutral equivalent is refused, not dropped.

type geminiPart struct {
	Text             *string             `json:"text"`
	Thought          *bool               `json:"thought"`
	FunctionCall     *geminiFunctionCall `json:"functionCall"`
	FunctionResponse *struct {
		Name     string          `json:"name"`
		ID       string          `json:"id"`
		Response json.RawMessage `json:"response"`
	} `json:"functionResponse"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
	FileData *struct {
		MimeType string `json:"mimeType"`
		FileURI  string `json:"fileUri"`
	} `json:"fileData"`
}

type geminiFunctionCall struct {
	Name string          `json:"name"`
	ID   string          `json:"id,omitempty"`
	Args json.RawMessage `json:"args"`
}

func (c geminiFunctionCall) toolCall(fallbackID string) ToolCall {
	if c.ID == "" {
		c.ID = fallbackID
	}
	if len(c.Args) == 0 {
		c.Args = json.RawMessage("{}")
	}
	return ToolCall{ID: c.ID, Name: c.Name, Args: c.Args}
}

type geminiContent struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

type geminiFunctionCallingConfig struct {
	Mode                 string   `json:"mode"`
	AllowedFunctionNames []string `json:"allowedFunctionNames"`
}

type geminiRequest struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction"`
	GenerationConfig  *struct {
		Temperature     *float64        `json:"temperature"`
		TopP            *float64        `json:"topP"`
		TopK            *float64        `json:"topK"`
		MaxOutputTokens *int            `json:"maxOutputTokens"`
		StopSequences   []string        `json:"stopSequences"`
		CandidateCount  *int            `json:"candidateCount"`
		ThinkingConfig  json.RawMessage `json:"thinkingConfig"`
	} `json:"generationConfig"`
	Tools []struct {
		FunctionDeclarations []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"functionDeclarations"`
	} `json:"tools"`
	ToolConfig *struct {
		FunctionCallingConfig *geminiFunctionCallingConfig `json:"functionCallingConfig"`
	} `json:"toolConfig"`
}

// geminiPartKind reports which payload a part carries. Gemini defines the five
// as alternatives, so a part with two of them has no neutral equivalent and is
// refused rather than resolved by field order.
func geminiPartKind(part geminiPart) (string, error) {
	candidates := []struct {
		name string
		set  bool
	}{
		{"text", part.Text != nil},
		{"functionCall", part.FunctionCall != nil},
		{"functionResponse", part.FunctionResponse != nil},
		{"inlineData", part.InlineData != nil},
		{"fileData", part.FileData != nil},
	}
	found := ""
	for _, candidate := range candidates {
		if !candidate.set {
			continue
		}
		if found != "" {
			return "", unsupported("gemini part with several payloads")
		}
		found = candidate.name
	}
	if found == "" {
		return "", unsupported("gemini part without a payload")
	}
	return found, nil
}

func parseGemini(body []byte, facts Facts) (Request, error) {
	var in geminiRequest
	if err := decodeRequest(body, &in); err != nil {
		return Request{}, err
	}
	if facts.Model == "" {
		// The body has no model field, so a request without a path model cannot
		// name the model it wants.
		return Request{}, fmt.Errorf("convert: gemini requires the model from the request path")
	}
	if len(in.Contents) == 0 {
		return Request{}, unsupported("gemini contents")
	}
	r := Request{Model: facts.Model, Stream: facts.Stream}
	if in.SystemInstruction != nil {
		if in.SystemInstruction.Role != "" && in.SystemInstruction.Role != "user" && in.SystemInstruction.Role != "system" {
			return Request{}, unsupported("gemini system instruction role")
		}
		parts, err := geminiPartsToIR(in.SystemInstruction.Parts)
		if err != nil {
			return Request{}, err
		}
		if err := addSystem(&r, parts); err != nil {
			return Request{}, err
		}
	}
	if cfg := in.GenerationConfig; cfg != nil {
		if cfg.TopK != nil || !isNull(cfg.ThinkingConfig) {
			return Request{}, unsupported("gemini topK or thinking config")
		}
		if cfg.CandidateCount != nil && *cfg.CandidateCount != 1 {
			return Request{}, unsupported("gemini candidateCount")
		}
		if cfg.MaxOutputTokens != nil {
			if *cfg.MaxOutputTokens < 1 {
				return Request{}, fmt.Errorf("convert: gemini maxOutputTokens must be positive")
			}
			r.MaxTokens = *cfg.MaxOutputTokens
		}
		r.Temperature, r.TopP = cfg.Temperature, cfg.TopP
		r.Stop = cfg.StopSequences
	}
	if in.ToolConfig != nil {
		mode, name, err := geminiToolChoice(in.ToolConfig.FunctionCallingConfig)
		if err != nil {
			return Request{}, err
		}
		r.ToolChoice, r.ToolChoiceName = mode, name
	}
	for _, group := range in.Tools {
		for _, decl := range group.FunctionDeclarations {
			if decl.Name == "" || (!isNull(decl.Parameters) && !object(decl.Parameters)) {
				return Request{}, unsupported("gemini function declaration")
			}
			r.Tools = append(r.Tools, Tool{Name: decl.Name, Description: decl.Description, Schema: decl.Parameters})
		}
	}
	for _, content := range in.Contents {
		if err := appendGeminiContent(&r, content); err != nil {
			return Request{}, err
		}
	}
	return r, nil
}

func geminiToolChoice(cfg *geminiFunctionCallingConfig) (string, string, error) {
	if cfg == nil {
		return "", "", nil
	}
	switch cfg.Mode {
	case "", "MODE_UNSPECIFIED":
		if len(cfg.AllowedFunctionNames) != 0 {
			return "", "", unsupported("gemini allowed function names without a mode")
		}
		return "", "", nil
	case "AUTO":
		return "auto", "", nil
	case "NONE":
		return "none", "", nil
	case "ANY":
		if len(cfg.AllowedFunctionNames) == 1 {
			return "function", cfg.AllowedFunctionNames[0], nil
		}
		if len(cfg.AllowedFunctionNames) > 1 {
			return "", "", unsupported("gemini several allowed function names")
		}
		return "required", "", nil
	}
	return "", "", unsupported("gemini function calling mode")
}

// geminiPartsToIR converts parts that carry content. Function payloads are
// handled by the caller because they decide the turn shape.
func geminiPartsToIR(parts []geminiPart) ([]Part, error) {
	out := make([]Part, 0, len(parts))
	for _, part := range parts {
		kind, err := geminiPartKind(part)
		if err != nil {
			return nil, err
		}
		if part.Thought != nil && *part.Thought && kind != "text" {
			return nil, unsupported("gemini thought on a non-text part")
		}
		switch kind {
		case "text":
			if part.Thought != nil && *part.Thought {
				return nil, unsupported("gemini thought content")
			}
			out = addText(out, *part.Text)
		case "inlineData":
			if part.InlineData.MimeType == "" || part.InlineData.Data == "" {
				return nil, unsupported("gemini inline data")
			}
			out = append(out, Part{Type: "image", ImageURL: "data:" + part.InlineData.MimeType + ";base64," + part.InlineData.Data})
		case "fileData":
			// A File API reference is not portable: the other protocols cannot
			// reach it and would have to upload the bytes themselves.
			return nil, unsupported("gemini file reference")
		default:
			return nil, unsupported("gemini function part outside a turn")
		}
	}
	return out, nil
}

type geminiResult struct {
	id   string
	name string
	text string
}

func appendGeminiContent(r *Request, content geminiContent) error {
	switch content.Role {
	case "user":
		if len(content.Parts) == 0 {
			return unsupported("gemini empty user turn")
		}
		results := make([]geminiResult, 0, len(content.Parts))
		parts := make([]Part, 0, len(content.Parts))
		for _, part := range content.Parts {
			kind, err := geminiPartKind(part)
			if err != nil {
				return err
			}
			switch kind {
			case "functionResponse":
				if part.FunctionResponse.Name == "" || !object(part.FunctionResponse.Response) {
					return unsupported("gemini function response")
				}
				text, err := geminiResponseText(part.FunctionResponse.Response)
				if err != nil {
					return err
				}
				results = append(results, geminiResult{id: part.FunctionResponse.ID, name: part.FunctionResponse.Name, text: text})
			case "functionCall":
				return unsupported("gemini function call in a user turn")
			default:
				one, err := geminiPartsToIR([]geminiPart{part})
				if err != nil {
					return err
				}
				parts = append(parts, one...)
			}
		}
		if len(results) > 0 {
			if len(parts) != 0 {
				return unsupported("gemini mixed function response and other content")
			}
			return appendGeminiResults(r, results)
		}
		if len(parts) == 0 {
			return unsupported("gemini empty user turn")
		}
		r.Messages = append(r.Messages, Message{Role: "user", Parts: parts})
		return nil
	case "model":
		msg := Message{Role: "assistant"}
		for _, part := range content.Parts {
			kind, err := geminiPartKind(part)
			if err != nil {
				return err
			}
			switch kind {
			case "functionCall":
				if part.Thought != nil && *part.Thought {
					return unsupported("gemini thought on a non-text part")
				}
				call := part.FunctionCall.toolCall(geminiCallID(len(r.Messages), len(msg.ToolCalls)))
				if !validCall(call) {
					return unsupported("gemini function call")
				}
				msg.ToolCalls = append(msg.ToolCalls, call)
			case "text":
				if part.Thought != nil && *part.Thought {
					return unsupported("gemini thought content")
				}
				msg.Parts = addText(msg.Parts, *part.Text)
			default:
				return unsupported("gemini model content part")
			}
		}
		if msg.Parts == nil && msg.ToolCalls == nil {
			return unsupported("gemini empty model turn")
		}
		r.Messages = append(r.Messages, msg)
		return nil
	}
	return unsupported("gemini content role")
}

// appendGeminiResults turns one user turn of function responses into tool
// messages. The turn index is captured before appending, because appending to
// r.Messages moves the assistant turn out of the last position.
func appendGeminiResults(r *Request, results []geminiResult) error {
	if len(r.Messages) == 0 || r.Messages[len(r.Messages)-1].Role != "assistant" {
		return unsupported("gemini function response without a model turn")
	}
	turn := len(r.Messages) - 1
	used := make(map[string]bool, len(results))
	for _, result := range results {
		id, err := geminiPendingCall(r.Messages[turn].ToolCalls, result.name, result.id, used)
		if err != nil {
			return err
		}
		r.Messages = append(r.Messages, Message{Role: "tool", ToolCallID: id, Parts: []Part{{Type: "text", Text: result.text}}})
	}
	return nil
}

// geminiCallID synthesizes the id Gemini does not provide. It is stable for a
// given position, so a result that arrives later can still find its call.
func geminiCallID(turn, index int) string {
	return fmt.Sprintf("gemini_%d_%d", turn, index)
}

// geminiPendingCall finds the first call with this function name that no
// earlier result has already answered, so two parallel calls to the same
// function each get their own answer.
func geminiPendingCall(calls []ToolCall, name, id string, used map[string]bool) (string, error) {
	if name == "" {
		return "", unsupported("gemini function response name")
	}
	for _, call := range calls {
		if call.Name == name && (id == "" || id == call.ID) && !used[call.ID] {
			used[call.ID] = true
			return call.ID, nil
		}
	}
	return "", unsupported("gemini function response without a matching call")
}

// geminiResponseText reads the text out of a function response. Gemini models
// the body as a free-form object; the {"result": ...} envelope is the shape the
// official SDKs use, and any other object is kept as its JSON text.
func geminiResponseText(raw json.RawMessage) (string, error) {
	if !object(raw) {
		return "", unsupported("gemini function response body")
	}
	var wrapper struct {
		Result *string `json:"result"`
	}
	if json.Unmarshal(raw, &wrapper) == nil && wrapper.Result != nil {
		return *wrapper.Result, nil
	}
	return string(raw), nil
}

// emitGemini writes the body only. The model and the streaming mode belong in
// the URL path, so the caller has to build models/{model}:generateContent or
// :streamGenerateContent itself; writing "stream" into the body would be a
// field the API does not define.
func emitGemini(r Request) ([]byte, error) {
	if r.MaxTokens < 0 {
		return nil, fmt.Errorf("convert: gemini maxOutputTokens")
	}
	if r.ParallelToolCalls != nil && !*r.ParallelToolCalls {
		// Gemini has no switch to forbid parallel calls.
		return nil, unsupported("gemini always allows parallel tool calls")
	}
	out := map[string]any{}
	if r.System != "" {
		out["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": r.System}}}
	}
	contents := make([]map[string]any, 0, len(r.Messages))
	for i := 0; i < len(r.Messages); i++ {
		m := r.Messages[i]
		if m.Role == "tool" {
			return nil, unsupported("gemini tool output without a call")
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		parts := make([]map[string]any, 0, len(m.Parts)+len(m.ToolCalls))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				parts = append(parts, map[string]any{"text": p.Text})
			case "image":
				media, data, ok := splitDataURL(p.ImageURL)
				if !ok {
					return nil, unsupported("gemini needs inline image data")
				}
				parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": media, "data": data}})
			}
		}
		for _, call := range m.ToolCalls {
			parts = append(parts, map[string]any{"functionCall": map[string]any{"name": call.Name, "args": call.Args}})
		}
		if len(parts) == 0 {
			return nil, unsupported("gemini empty turn")
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
		// Gemini carries function responses in a user turn, one per result.
		var results []map[string]any
		for i+1 < len(r.Messages) && r.Messages[i+1].Role == "tool" {
			i++
			tool := r.Messages[i]
			text, err := textOutput(tool.Parts)
			if err != nil {
				return nil, err
			}
			name, err := geminiCallName(m.ToolCalls, tool.ToolCallID)
			if err != nil {
				return nil, err
			}
			results = append(results, map[string]any{"functionResponse": map[string]any{
				"name": name, "response": map[string]any{"result": text}}})
		}
		if len(results) > 0 {
			contents = append(contents, map[string]any{"role": "user", "parts": results})
		}
	}
	out["contents"] = contents
	cfg := map[string]any{}
	if r.MaxTokens > 0 {
		cfg["maxOutputTokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		cfg["temperature"] = *r.Temperature
	}
	if r.TopP != nil {
		cfg["topP"] = *r.TopP
	}
	if len(r.Stop) > 0 {
		cfg["stopSequences"] = r.Stop
	}
	if len(cfg) > 0 {
		out["generationConfig"] = cfg
	}
	if len(r.Tools) > 0 {
		decls := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			if tool.Strict != nil && *tool.Strict {
				return nil, unsupported("gemini has no strict tool schemas")
			}
			decls = append(decls, map[string]any{"name": tool.Name, "description": tool.Description, "parameters": toolSchema(tool)})
		}
		out["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}
	if r.ToolChoice != "" {
		mode := map[string]string{"auto": "AUTO", "required": "ANY", "none": "NONE", "function": "ANY"}[r.ToolChoice]
		if mode == "" {
			return nil, unsupported("gemini function calling mode")
		}
		calling := map[string]any{"mode": mode}
		if r.ToolChoice == "function" {
			calling["allowedFunctionNames"] = []string{r.ToolChoiceName}
		}
		out["toolConfig"] = map[string]any{"functionCallingConfig": calling}
	}
	return json.Marshal(out)
}

func geminiCallName(calls []ToolCall, id string) (string, error) {
	for _, call := range calls {
		if call.ID == id {
			return call.Name, nil
		}
	}
	return "", unsupported("gemini tool output without a matching call")
}

type geminiUsage struct {
	Prompt     *int `json:"promptTokenCount"`
	Candidates *int `json:"candidatesTokenCount"`
	Total      *int `json:"totalTokenCount"`
	Cached     int  `json:"cachedContentTokenCount"`
	Thoughts   int  `json:"thoughtsTokenCount"`
	ToolUse    int  `json:"toolUsePromptTokenCount"`
}

func parseGeminiResponse(body []byte) (Response, error) {
	var in struct {
		Candidates []struct {
			Content      geminiContent `json:"content"`
			FinishReason string        `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback json.RawMessage `json:"promptFeedback"`
		UsageMetadata  *geminiUsage    `json:"usageMetadata"`
		ModelVersion   string          `json:"modelVersion"`
		ResponseID     string          `json:"responseId"`
	}
	if json.Unmarshal(body, &in) != nil || len(in.Candidates) != 1 {
		return Response{}, fmt.Errorf("convert: invalid gemini response envelope")
	}
	if !isNull(in.PromptFeedback) {
		var feedback struct {
			BlockReason string `json:"blockReason"`
		}
		if json.Unmarshal(in.PromptFeedback, &feedback) != nil || feedback.BlockReason != "" {
			return Response{}, unsupported("gemini blocked prompt")
		}
	}
	resp := Response{ID: in.ResponseID, Model: in.ModelVersion}
	candidate := in.Candidates[0]
	if candidate.Content.Role != "" && candidate.Content.Role != "model" {
		return Response{}, unsupported("gemini response role")
	}
	for _, part := range candidate.Content.Parts {
		kind, err := geminiPartKind(part)
		if err != nil {
			return Response{}, err
		}
		switch kind {
		case "functionCall":
			call := part.FunctionCall.toolCall(geminiCallID(0, len(resp.ToolCalls)))
			if !validCall(call) {
				return Response{}, unsupported("gemini function call output")
			}
			resp.ToolCalls = append(resp.ToolCalls, call)
		case "text":
			if part.Thought != nil && *part.Thought {
				return Response{}, unsupported("gemini thought output")
			}
			resp.Parts = addText(resp.Parts, *part.Text)
		default:
			return Response{}, unsupported("gemini response part")
		}
	}
	if len(resp.ToolCalls) > 0 {
		resp.FinishReason = finishTool
	} else {
		switch candidate.FinishReason {
		case "STOP", "":
			resp.FinishReason = finishStop
		case "MAX_TOKENS":
			resp.FinishReason = finishLength
		case "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
			resp.FinishReason = finishFilter
		default:
			return Response{}, unsupported("gemini finish reason")
		}
	}
	if in.UsageMetadata != nil {
		usage := in.UsageMetadata
		if usage.Prompt == nil || usage.Candidates == nil {
			return Response{}, unsupported("gemini usage shape")
		}
		// totalTokenCount is the sum of the four counts, so both the tool-use
		// prompt tokens (an input class) and the thought tokens (an output
		// class) have to be folded back in for the total to agree.
		prompt := *usage.Prompt + usage.ToolUse
		completion := *usage.Candidates + usage.Thoughts
		if err := resp.setUsage(&prompt, &completion, usage.Total); err != nil {
			return Response{}, err
		}
		resp.CachedInputTokens, resp.ReasoningTokens = usage.Cached, usage.Thoughts
	}
	return resp, nil
}

func emitGeminiResponse(r Response) ([]byte, error) {
	if !r.UsageKnown {
		return nil, unsupported("gemini response requires usage")
	}
	if r.ReasoningTokens > r.OutputTokens {
		return nil, fmt.Errorf("convert: inconsistent token usage")
	}
	parts := make([]map[string]any, 0, len(r.Parts)+len(r.ToolCalls))
	for _, p := range r.Parts {
		if p.Type != "text" {
			return nil, unsupported("gemini non-text output")
		}
		parts = append(parts, map[string]any{"text": p.Text})
	}
	for _, call := range r.ToolCalls {
		parts = append(parts, map[string]any{"functionCall": map[string]any{"name": call.Name, "args": call.Args}})
	}
	finish := "STOP"
	switch r.FinishReason {
	case finishStop, finishTool, finishSequence:
	case finishLength:
		finish = "MAX_TOKENS"
	case finishFilter:
		finish = "SAFETY"
	default:
		return nil, unsupported("finish reason for gemini")
	}
	// candidatesTokenCount excludes thoughts, and the four counts have to add up
	// to totalTokenCount for a reader that trusts the total.
	usage := map[string]any{
		"promptTokenCount":     r.InputTokens,
		"candidatesTokenCount": r.OutputTokens - r.ReasoningTokens,
		"totalTokenCount":      r.InputTokens + r.OutputTokens,
	}
	if r.ReasoningTokens != 0 {
		usage["thoughtsTokenCount"] = r.ReasoningTokens
	}
	if r.CachedInputTokens != 0 {
		usage["cachedContentTokenCount"] = r.CachedInputTokens
	}
	out := map[string]any{
		"candidates": []map[string]any{{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": finish,
			"index":        0,
		}},
		"usageMetadata": usage,
	}
	if r.ID != "" {
		out["responseId"] = r.ID
	}
	if r.Model != "" {
		out["modelVersion"] = r.Model
	}
	return json.Marshal(out)
}
