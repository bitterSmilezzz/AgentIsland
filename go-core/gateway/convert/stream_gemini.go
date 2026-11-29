package convert

import (
	"encoding/json"
	"fmt"
)

// Gemini signals completion with a candidate's finishReason. The last usage
// snapshot may arrive afterward in a chunk with no candidates.
type geminiStreamParser struct {
	next int
	ids  map[string]bool
	done bool
}

func (p *geminiStreamParser) Done() bool { return p.done }

func (p *geminiStreamParser) Parse(payload []byte) ([]Delta, error) {
	var chunk struct {
		Candidates []struct {
			Index   int `json:"index"`
			Content struct {
				Role  string            `json:"role"`
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
			Finish       string          `json:"finishReason"`
			Grounding    json.RawMessage `json:"groundingMetadata"`
			Citations    json.RawMessage `json:"citationMetadata"`
			Logprobs     json.RawMessage `json:"logprobsResult"`
			URLContext   json.RawMessage `json:"urlContextMetadata"`
			Continuation string          `json:"continuationToken"`
		} `json:"candidates"`
		Feedback *struct {
			Block string `json:"blockReason"`
		} `json:"promptFeedback"`
		Usage *geminiUsage    `json:"usageMetadata"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(payload, &chunk) != nil || !object(payload) {
		return nil, fmt.Errorf("convert: invalid Gemini stream frame")
	}
	if !isNull(chunk.Error) || (chunk.Feedback != nil && chunk.Feedback.Block != "" && chunk.Feedback.Block != "BLOCK_REASON_UNSPECIFIED") {
		return nil, unsupported("Gemini upstream error or blocked prompt")
	}
	if len(chunk.Candidates) > 1 || (p.done && len(chunk.Candidates) != 0) {
		return nil, unsupported("Gemini stream candidate sequence")
	}
	var out []Delta
	if chunk.Usage != nil {
		u, err := chunk.Usage.streamUsage()
		if err != nil {
			return nil, err
		}
		out = append(out, Delta{Kind: DeltaUsage, Usage: u})
	}
	if len(chunk.Candidates) == 0 {
		if chunk.Usage == nil && chunk.Feedback == nil {
			return nil, unsupported("empty Gemini stream frame")
		}
		return out, nil
	}
	candidate := chunk.Candidates[0]
	if candidate.Index != 0 || (candidate.Content.Role != "" && candidate.Content.Role != "model") {
		return nil, unsupported("Gemini stream candidate index or role")
	}
	if !isNull(candidate.Grounding) || !isNull(candidate.Citations) || !isNull(candidate.Logprobs) || !isNull(candidate.URLContext) || candidate.Continuation != "" {
		return nil, unsupported("Gemini annotated or resumable output")
	}
	for _, body := range candidate.Content.Parts {
		var part geminiPart
		if err := decodeRequest(body, &part); err != nil {
			return nil, err
		}
		if part.Thought != nil && *part.Thought {
			return nil, unsupported("Gemini thought output")
		}
		kind, err := geminiPartKind(part)
		if err != nil {
			return nil, err
		}
		switch kind {
		case "text":
			if *part.Text != "" {
				out = append(out, Delta{Kind: DeltaText, Text: *part.Text})
			}
		case "functionCall":
			index := p.next
			call := part.FunctionCall.toolCall(geminiCallID(0, index))
			if p.ids == nil {
				p.ids = make(map[string]bool)
			}
			if !validCall(call) || p.ids[call.ID] || index >= 1024 {
				return nil, unsupported("invalid or repeated Gemini stream tool call")
			}
			p.ids[call.ID] = true
			p.next++
			out = append(out, Delta{Kind: DeltaToolStart, Index: index, ID: call.ID, Name: call.Name}, Delta{Kind: DeltaToolArgs, Index: index, Args: string(call.Args)})
		default:
			return nil, unsupported("Gemini stream output part")
		}
	}
	if candidate.Finish != "" && candidate.Finish != "FINISH_REASON_UNSPECIFIED" {
		finish, err := parseGeminiFinish(candidate.Finish, p.next != 0)
		if err != nil {
			return nil, err
		}
		p.done = true
		out = append(out, Delta{Kind: DeltaFinish, Finish: finish})
	}
	return out, nil
}

func parseGeminiFinish(reason string, hasTools bool) (string, error) {
	switch reason {
	case "STOP", "":
		if hasTools {
			return finishTool, nil
		}
		return finishStop, nil
	case "MAX_TOKENS":
		return finishLength, nil
	case "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return finishFilter, nil
	}
	return "", unsupported("Gemini finish reason")
}

func (u geminiUsage) streamUsage() (*Usage, error) {
	value := func(n *int) int {
		if n == nil {
			return 0
		}
		return *n
	}
	prompt, completion := value(u.Prompt), value(u.Candidates)
	if u.Prompt == nil && u.Candidates == nil && u.Total == nil {
		return nil, unsupported("Gemini usage without token counts")
	}
	if prompt < 0 || completion < 0 || u.Cached < 0 || u.Cached > prompt || u.ToolUse < 0 || u.Thoughts < 0 {
		return nil, unsupported("invalid Gemini token counts")
	}
	input, output := prompt+u.ToolUse, completion+u.Thoughts
	if input < 0 || output < 0 || input+output < 0 || (u.Total != nil && *u.Total != input+output) {
		return nil, unsupported("inconsistent Gemini token total")
	}
	return &Usage{InputTokens: input, OutputTokens: output, CachedInputTokens: u.Cached, ReasoningTokens: u.Thoughts}, nil
}

type geminiStreamWriter struct {
	meta   StreamMeta
	tools  streamToolBuffer
	usage  *Usage
	finish string
}

func (w *geminiStreamWriter) frame(part any, finish string) ([][]byte, error) {
	candidate := map[string]any{"index": 0}
	if part != nil {
		candidate["content"] = map[string]any{"role": "model", "parts": []any{part}}
	}
	if finish != "" {
		candidate["finishReason"] = finish
	}
	payload := map[string]any{"candidates": []any{candidate}}
	if w.meta.ID != "" {
		payload["responseId"] = w.meta.ID
	}
	if w.meta.Model != "" {
		payload["modelVersion"] = w.meta.Model
	}
	if finish != "" && w.usage != nil {
		u := w.usage
		if u.InputTokens < 0 || u.OutputTokens < 0 || u.CachedInputTokens < 0 || u.CachedInputTokens > u.InputTokens || u.ReasoningTokens < 0 || u.ReasoningTokens > u.OutputTokens || u.InputTokens+u.OutputTokens < 0 {
			return nil, unsupported("invalid Gemini output usage")
		}
		payload["usageMetadata"] = map[string]any{
			"promptTokenCount":        u.InputTokens,
			"candidatesTokenCount":    u.OutputTokens - u.ReasoningTokens,
			"totalTokenCount":         u.InputTokens + u.OutputTokens,
			"cachedContentTokenCount": u.CachedInputTokens,
			"thoughtsTokenCount":      u.ReasoningTokens,
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return [][]byte{[]byte("data: " + string(body) + "\n\n")}, nil
}

func (w *geminiStreamWriter) Write(delta Delta) ([][]byte, error) {
	if w.finish != "" && delta.Kind != DeltaUsage {
		return nil, unsupported("Gemini stream output after finish")
	}
	switch delta.Kind {
	case DeltaText:
		if len(w.tools.calls) != 0 {
			return nil, unsupported("text after a buffered Gemini tool call")
		}
		return w.frame(map[string]any{"text": delta.Text}, "")
	case DeltaToolStart, DeltaToolArgs:
		return nil, w.tools.add(delta)
	case DeltaFinish:
		w.finish = delta.Finish
	case DeltaUsage:
		if delta.Usage != nil {
			if w.usage == nil {
				w.usage = &Usage{}
			}
			w.usage.Merge(delta.Usage)
		}
	default:
		return nil, unsupported("Gemini stream delta")
	}
	return nil, nil
}

func (w *geminiStreamWriter) Close() ([][]byte, error) {
	finish := w.finish
	switch w.finish {
	case finishStop, finishSequence, finishTool:
		finish = "STOP"
	case finishLength:
		finish = "MAX_TOKENS"
	case finishFilter:
		finish = "SAFETY"
	default:
		return nil, unsupported("Gemini stream missing or unsupported finish")
	}
	if (len(w.tools.calls) != 0) != (w.finish == finishTool) {
		return nil, unsupported("Gemini tool finish disagrees with output")
	}
	frames := make([][]byte, 0, len(w.tools.calls)+1)
	for _, call := range w.tools.calls {
		args, err := call.object()
		if err != nil {
			return nil, err
		}
		part := map[string]any{"functionCall": geminiFunctionCall{ID: call.id, Name: call.name, Args: args}}
		piece, err := w.frame(part, "")
		if err != nil {
			return nil, err
		}
		frames = append(frames, piece...)
	}
	tail, err := w.frame(nil, finish)
	if err != nil {
		return nil, err
	}
	return append(frames, tail...), nil
}
