package convert

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agentisland.local/core/gateway"
)

// A stream is converted frame by frame: an upstream SSE payload becomes zero or
// more neutral deltas, and each delta is written in the client's protocol.
// Nothing is buffered across frames except the little state a protocol needs to
// keep its own frame order valid, so time to first byte stays the upstream's.
//
// Two fidelity limits are recorded here instead of hidden, because refusing
// them would remove streaming from the pairs that matter most:
//
//   - Messages states input_tokens in message_start, which precedes the content.
//     A Chat upstream reports usage only in its last chunk, so the message_start
//     value is 0 and the true count is also written into message_delta.
//   - Gemini expresses a function call as a complete JSON object rather than an
//     argument fragment, so a Gemini target buffers arguments until the call is
//     complete.

// Delta kinds. Each delta is one incremental fact about the reply.
const (
	DeltaText      = "text"
	DeltaToolStart = "tool_start"
	DeltaToolArgs  = "tool_args"
	DeltaFinish    = "finish"
	DeltaUsage     = "usage"
)

// Usage is the token accounting a stream reported.
type Usage struct {
	InputTokens           int
	OutputTokens          int
	CachedInputTokens     int
	CacheWriteInputTokens int
	ReasoningTokens       int
	// Images counts the pictures an image endpoint produced. It is a count,
	// not a token count: image endpoints are billed per picture by most
	// providers, and a reply that states neither usage envelope nor data
	// length leaves this at zero, which reads as "not measured" because the
	// ledger only records a usage map when something was actually read.
	Images int
}

// Merge records every field the other report knows, because a protocol may
// state usage in more than one frame (Messages puts input in message_start and
// output in message_delta). A zero means "not reported here", not "zero".
func (u *Usage) Merge(other *Usage) {
	if other == nil {
		return
	}
	if other.InputTokens != 0 {
		u.InputTokens = other.InputTokens
	}
	if other.OutputTokens != 0 {
		u.OutputTokens = other.OutputTokens
	}
	if other.CachedInputTokens != 0 {
		u.CachedInputTokens = other.CachedInputTokens
	}
	if other.CacheWriteInputTokens != 0 {
		u.CacheWriteInputTokens = other.CacheWriteInputTokens
	}
	if other.ReasoningTokens != 0 {
		u.ReasoningTokens = other.ReasoningTokens
	}
}

// Delta is one incremental piece of a streamed reply.
type Delta struct {
	Kind   string
	Text   string
	Index  int // tool call position within the reply
	ID     string
	Name   string
	Args   string
	Finish string
	Usage  *Usage
}

// Some target formats need tool arguments in contiguous blocks. The buffer
// keeps arrival order across calls while allowing their arguments to interleave.
type streamToolBuffer struct {
	calls   []*bufferedStreamTool
	byIndex map[int]*bufferedStreamTool
	ids     map[string]bool
	bytes   int
}

type bufferedStreamTool struct {
	id, name string
	args     strings.Builder
}

func (b *streamToolBuffer) add(delta Delta) error {
	const totalLimit = 1 << 20
	switch delta.Kind {
	case DeltaToolStart:
		if delta.Index < 0 || delta.ID == "" || delta.Name == "" || len(b.calls) >= 1024 ||
			b.byIndex[delta.Index] != nil || b.ids[delta.ID] || len(delta.ID)+len(delta.Name) > totalLimit-b.bytes {
			return unsupported("invalid or oversize stream tool start")
		}
		if b.byIndex == nil {
			b.byIndex = make(map[int]*bufferedStreamTool)
			b.ids = make(map[string]bool)
		}
		call := &bufferedStreamTool{id: delta.ID, name: delta.Name}
		b.calls = append(b.calls, call)
		b.byIndex[delta.Index], b.ids[delta.ID] = call, true
		b.bytes += len(delta.ID) + len(delta.Name)
	case DeltaToolArgs:
		call := b.byIndex[delta.Index]
		if call == nil || len(delta.Args) > totalLimit-b.bytes {
			return unsupported("invalid or oversize stream tool arguments")
		}
		call.args.WriteString(delta.Args)
		b.bytes += len(delta.Args)
	}
	return nil
}

func (c *bufferedStreamTool) object() (json.RawMessage, error) {
	args := json.RawMessage(c.args.String())
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !object(args) {
		return nil, unsupported("stream tool arguments must be a JSON object")
	}
	return args, nil
}

// StreamParser decodes upstream SSE payloads into deltas. It keeps state,
// because a protocol that numbers its content blocks has to map those numbers
// onto the neutral tool-call positions.
type StreamParser interface {
	Parse(payload []byte) ([]Delta, error)
	// Done reports whether the terminal frame has been seen. A stream that ends
	// without it is an interrupted stream, not a finished one.
	Done() bool
}

// NewStreamParser returns the parser for an upstream protocol.
func NewStreamParser(from gateway.Protocol) (StreamParser, error) {
	switch from {
	case gateway.ProtocolChat:
		return &chatStreamParser{}, nil
	case gateway.ProtocolMessages:
		return &messagesStreamParser{blocks: map[int]int{}}, nil
	case gateway.ProtocolResponses:
		return newResponsesStreamParser(), nil
	case gateway.ProtocolGemini:
		return &geminiStreamParser{}, nil
	}
	return nil, unsupported("streaming from " + string(from))
}

// StreamMeta is what a writer needs before the first frame.
type StreamMeta struct {
	Model string
	ID    string
}

// StreamWriter encodes deltas as the client's SSE frames. Every returned slice
// is one complete frame, including its blank line.
type StreamWriter interface {
	Write(delta Delta) ([][]byte, error)
	Close() ([][]byte, error)
}

// NewStreamWriter returns the writer for a client protocol.
func NewStreamWriter(to gateway.Protocol, meta StreamMeta) (StreamWriter, error) {
	switch to {
	case gateway.ProtocolChat:
		return &chatStreamWriter{meta: meta, created: time.Now().Unix()}, nil
	case gateway.ProtocolMessages:
		return &messagesStreamWriter{meta: meta, open: -1}, nil
	case gateway.ProtocolResponses:
		return newResponsesStreamWriter(meta), nil
	case gateway.ProtocolGemini:
		return &geminiStreamWriter{meta: meta}, nil
	}
	return nil, unsupported("streaming to " + string(to))
}

// --- Chat -----------------------------------------------------------------

type chatStreamParser struct{ done bool }

func (p *chatStreamParser) Done() bool { return p.done }

func (p *chatStreamParser) Parse(payload []byte) ([]Delta, error) {
	if string(payload) == "[DONE]" {
		p.done = true
		return nil, nil
	}
	var in struct {
		Choices []struct {
			Delta struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			Prompt        *int `json:"prompt_tokens"`
			Completion    *int `json:"completion_tokens"`
			PromptDetails struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails struct {
				Reasoning int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("convert: invalid chat stream frame")
	}
	if len(in.Choices) > 1 {
		return nil, unsupported("chat stream with several choices")
	}
	var out []Delta
	for _, choice := range in.Choices {
		if choice.Delta.Content != nil && *choice.Delta.Content != "" {
			out = append(out, Delta{Kind: DeltaText, Text: *choice.Delta.Content})
		}
		for _, call := range choice.Delta.ToolCalls {
			if call.ID != "" || call.Function.Name != "" {
				out = append(out, Delta{Kind: DeltaToolStart, Index: call.Index, ID: call.ID, Name: call.Function.Name})
			}
			if call.Function.Arguments != "" {
				out = append(out, Delta{Kind: DeltaToolArgs, Index: call.Index, Args: call.Function.Arguments})
			}
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			finish, err := parseChatFinish(*choice.FinishReason)
			if err != nil {
				return nil, err
			}
			out = append(out, Delta{Kind: DeltaFinish, Finish: finish})
		}
	}
	if in.Usage != nil {
		usage := &Usage{CachedInputTokens: in.Usage.PromptDetails.Cached, ReasoningTokens: in.Usage.CompletionDetails.Reasoning}
		if in.Usage.Prompt != nil {
			usage.InputTokens = *in.Usage.Prompt
		}
		if in.Usage.Completion != nil {
			usage.OutputTokens = *in.Usage.Completion
		}
		out = append(out, Delta{Kind: DeltaUsage, Usage: usage})
	}
	return out, nil
}

type chatStreamWriter struct {
	meta     StreamMeta
	created  int64
	roleSent bool
	usage    *Usage
}

func (w *chatStreamWriter) envelope(delta map[string]any, finish any) ([]byte, error) {
	if !w.roleSent {
		if _, ok := delta["role"]; !ok {
			delta["role"] = "assistant"
		}
		w.roleSent = true
	}
	id := w.meta.ID
	if id == "" {
		id = "chatcmpl-gateway"
	}
	frame, err := json.Marshal(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": w.created, "model": w.meta.Model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
	if err != nil {
		return nil, err
	}
	return []byte("data: " + string(frame) + "\n\n"), nil
}

func (w *chatStreamWriter) Write(delta Delta) ([][]byte, error) {
	switch delta.Kind {
	case DeltaText:
		frame, err := w.envelope(map[string]any{"content": delta.Text}, nil)
		return one(frame, err)
	case DeltaToolStart:
		frame, err := w.envelope(map[string]any{"tool_calls": []any{map[string]any{
			"index": delta.Index, "id": delta.ID, "type": "function",
			"function": map[string]any{"name": delta.Name, "arguments": ""},
		}}}, nil)
		return one(frame, err)
	case DeltaToolArgs:
		frame, err := w.envelope(map[string]any{"tool_calls": []any{map[string]any{
			"index": delta.Index, "function": map[string]any{"arguments": delta.Args},
		}}}, nil)
		return one(frame, err)
	case DeltaFinish:
		finish, err := emitChatFinish(delta.Finish)
		if err != nil {
			return nil, err
		}
		frame, err := w.envelope(map[string]any{}, finish)
		return one(frame, err)
	case DeltaUsage:
		// A protocol may split usage across frames (Messages states input in
		// message_start and output in message_delta), so the reports merge
		// instead of the last one replacing the rest.
		if delta.Usage == nil {
			return nil, nil
		}
		if w.usage == nil {
			w.usage = &Usage{}
		}
		w.usage.Merge(delta.Usage)
		return nil, nil
	}
	return nil, unsupported("chat stream delta")
}

// Close writes the usage chunk last and then the terminator, which is the order
// a Chat client expects regardless of where the upstream reported usage.
func (w *chatStreamWriter) Close() ([][]byte, error) {
	var frames [][]byte
	if w.usage != nil {
		id := w.meta.ID
		if id == "" {
			id = "chatcmpl-gateway"
		}
		usage := map[string]any{
			"prompt_tokens":     w.usage.InputTokens,
			"completion_tokens": w.usage.OutputTokens,
			"total_tokens":      w.usage.InputTokens + w.usage.OutputTokens,
		}
		if w.usage.CachedInputTokens != 0 {
			usage["prompt_tokens_details"] = map[string]any{"cached_tokens": w.usage.CachedInputTokens}
		}
		if w.usage.ReasoningTokens != 0 {
			usage["completion_tokens_details"] = map[string]any{"reasoning_tokens": w.usage.ReasoningTokens}
		}
		frame, err := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": w.created, "model": w.meta.Model,
			"choices": []any{}, "usage": usage,
		})
		if err != nil {
			return nil, err
		}
		frames = append(frames, []byte("data: "+string(frame)+"\n\n"))
	}
	return append(frames, []byte("data: [DONE]\n\n")), nil
}

// --- Messages -------------------------------------------------------------

type messagesStreamParser struct {
	blocks map[int]int // messages content-block index -> neutral tool position
	usage  messagesStreamUsage
	next   int
	done   bool
}

func (p *messagesStreamParser) Done() bool { return p.done }

func (p *messagesStreamParser) Parse(payload []byte) ([]Delta, error) {
	var in struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			Usage *messagesStreamUsage `json:"usage"`
		} `json:"message"`
		ContentBlock struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Usage *messagesStreamUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("convert: invalid messages stream frame")
	}
	var out []Delta
	switch in.Type {
	case "message_start":
		if usage := p.usage.observe(in.Message.Usage); usage != nil {
			out = append(out, Delta{Kind: DeltaUsage, Usage: usage})
		}
	case "content_block_start":
		if in.ContentBlock.Type == "tool_use" {
			position := p.next
			p.next++
			p.blocks[in.Index] = position
			out = append(out, Delta{Kind: DeltaToolStart, Index: position, ID: in.ContentBlock.ID, Name: in.ContentBlock.Name})
		}
	case "content_block_delta":
		switch in.Delta.Type {
		case "text_delta":
			if in.Delta.Text != "" {
				out = append(out, Delta{Kind: DeltaText, Text: in.Delta.Text})
			}
		case "input_json_delta":
			position, ok := p.blocks[in.Index]
			if !ok {
				return nil, unsupported("messages argument delta without a tool block")
			}
			if in.Delta.PartialJSON != "" {
				out = append(out, Delta{Kind: DeltaToolArgs, Index: position, Args: in.Delta.PartialJSON})
			}
		case "thinking_delta", "signature_delta":
			return nil, unsupported("messages thinking stream")
		}
	case "message_delta":
		if in.Delta.StopReason != "" {
			finish, err := parseMessagesStop(in.Delta.StopReason)
			if err != nil {
				return nil, err
			}
			out = append(out, Delta{Kind: DeltaFinish, Finish: finish})
		}
		if in.Usage != nil {
			if usage := p.usage.observe(in.Usage); usage != nil {
				out = append(out, Delta{Kind: DeltaUsage, Usage: usage})
			}
		}
	case "message_stop":
		p.done = true
	case "content_block_stop", "ping":
		// Block boundaries carry no content of their own; the writer decides
		// where its own protocol puts them.
	case "error":
		return nil, fmt.Errorf("convert: messages stream error")
	default:
		return nil, unsupported("messages stream event " + in.Type)
	}
	return out, nil
}

type messagesStreamWriter struct {
	meta      StreamMeta
	started   bool
	nextBlock int
	textBlock int
	tools     streamToolBuffer
	open      int // block index currently open, -1 when none
	usage     Usage
	finish    string
}

func messagesFrame(event string, body map[string]any) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return []byte("event: " + event + "\ndata: " + string(data) + "\n\n"), nil
}

func (w *messagesStreamWriter) start() ([][]byte, error) {
	if w.started {
		return nil, nil
	}
	w.started = true
	id := w.meta.ID
	if id == "" {
		id = "msg_gateway"
	}
	frame, err := messagesFrame("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": w.meta.Model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": messagesUsageFields(w.usage, 0),
		},
	})
	if err != nil {
		return nil, err
	}
	return [][]byte{frame}, nil
}

func (w *messagesStreamWriter) closeOpen() ([][]byte, error) {
	if w.open < 0 {
		return nil, nil
	}
	index := w.open
	w.open = -1
	frame, err := messagesFrame("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
	if err != nil {
		return nil, err
	}
	return [][]byte{frame}, nil
}

func (w *messagesStreamWriter) Write(delta Delta) ([][]byte, error) {
	switch delta.Kind {
	case DeltaText:
		if len(w.tools.calls) != 0 {
			return nil, unsupported("text after buffered Messages tool calls")
		}
		frames, err := w.start()
		if err != nil {
			return nil, err
		}
		if w.textBlock < 0 || w.open != w.textBlock {
			closed, err := w.closeOpen()
			if err != nil {
				return nil, err
			}
			frames = append(frames, closed...)
			w.textBlock = w.nextBlock
			w.nextBlock++
			w.open = w.textBlock
			block, err := messagesFrame("content_block_start", map[string]any{
				"type": "content_block_start", "index": w.textBlock,
				"content_block": map[string]any{"type": "text", "text": ""},
			})
			if err != nil {
				return nil, err
			}
			frames = append(frames, block)
		}
		piece, err := messagesFrame("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": w.textBlock,
			"delta": map[string]any{"type": "text_delta", "text": delta.Text},
		})
		if err != nil {
			return nil, err
		}
		return append(frames, piece), nil
	case DeltaToolStart, DeltaToolArgs:
		return nil, w.tools.add(delta)
	case DeltaFinish:
		w.finish = delta.Finish
		return nil, nil
	case DeltaUsage:
		if delta.Usage == nil {
			return nil, nil
		}
		w.usage.Merge(delta.Usage)
		return nil, nil
	}
	return nil, unsupported("messages stream delta")
}

// Close emits the stop reason and the usage together, then the terminator, so
// a client that only reads the tail still gets the whole accounting.
func (w *messagesStreamWriter) Close() ([][]byte, error) {
	frames, err := w.start()
	if err != nil {
		return nil, err
	}
	closed, err := w.closeOpen()
	if err != nil {
		return nil, err
	}
	frames = append(frames, closed...)
	finish := w.finish
	if finish == "" {
		// Close is only reached when the upstream declared the stream complete,
		// so a missing stop reason is a normal end rather than an unknown one.
		finish = finishStop
	}
	if (len(w.tools.calls) != 0) != (finish == finishTool) {
		return nil, unsupported("Messages tool finish disagrees with output")
	}
	for _, call := range w.tools.calls {
		args, err := call.object()
		if err != nil {
			return nil, err
		}
		index := w.nextBlock
		w.nextBlock++
		start, err := messagesFrame("content_block_start", map[string]any{
			"type": "content_block_start", "index": index,
			"content_block": map[string]any{"type": "tool_use", "id": call.id, "name": call.name, "input": map[string]any{}},
		})
		if err != nil {
			return nil, err
		}
		piece, err := messagesFrame("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": string(args)},
		})
		if err != nil {
			return nil, err
		}
		w.open = index
		end, err := w.closeOpen()
		if err != nil {
			return nil, err
		}
		frames = append(append(frames, start, piece), end...)
	}
	stop, err := emitMessagesStop(finish)
	if err != nil {
		return nil, err
	}
	usage := messagesUsageFields(w.usage, w.usage.OutputTokens)
	delta, err := messagesFrame("message_delta", map[string]any{
		"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": usage,
	})
	if err != nil {
		return nil, err
	}
	stop_, err := messagesFrame("message_stop", map[string]any{"type": "message_stop"})
	if err != nil {
		return nil, err
	}
	return append(frames, delta, stop_), nil
}

func messagesUsageFields(usage Usage, output int) map[string]any {
	fields := map[string]any{
		"input_tokens":  usage.InputTokens - usage.CachedInputTokens - usage.CacheWriteInputTokens,
		"output_tokens": output,
	}
	if usage.CachedInputTokens != 0 {
		fields["cache_read_input_tokens"] = usage.CachedInputTokens
	}
	if usage.CacheWriteInputTokens != 0 {
		fields["cache_creation_input_tokens"] = usage.CacheWriteInputTokens
	}
	return fields
}

func one(frame []byte, err error) ([][]byte, error) {
	if err != nil {
		return nil, err
	}
	return [][]byte{frame}, nil
}
