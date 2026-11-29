package convert

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Responses repeats streamed data in its final snapshots. Bound the retained
// text, arguments and identifiers, as well as the number of items and parts.
const (
	responsesStreamMaxBytes = 1 << 20
	responsesStreamMaxSlots = 1024
	// A snapshot can contain escaped JSON strings (up to six bytes per byte
	// retained) plus the item/part envelopes.
	responsesStreamMaxFrame = 8 << 20
)

type responsesStreamBudget struct{ bytes, slots int }

func (b *responsesStreamBudget) add(bytes, slots int) error {
	if bytes > responsesStreamMaxBytes-b.bytes || slots > responsesStreamMaxSlots-b.slots {
		return unsupported("responses stream exceeds reply limit")
	}
	b.bytes += bytes
	b.slots += slots
	return nil
}

type responsesStreamPart struct {
	Type        string            `json:"type"`
	Text        *string           `json:"text"`
	Annotations []json.RawMessage `json:"annotations"`
	Logprobs    []json.RawMessage `json:"logprobs"`
}

func (p *responsesStreamPart) validate() error {
	if p.Type != "output_text" || len(p.Annotations) != 0 || len(p.Logprobs) != 0 {
		return unsupported("responses stream content part")
	}
	if p.Text == nil {
		return invalidResponsesStream("missing content text")
	}
	return nil
}

type responsesStreamItem struct {
	ID        string                `json:"id"`
	Type      string                `json:"type"`
	Status    string                `json:"status"`
	Role      string                `json:"role"`
	Phase     string                `json:"phase"`
	Content   []responsesStreamPart `json:"content"`
	CallID    string                `json:"call_id"`
	Name      string                `json:"name"`
	Arguments *string               `json:"arguments"`
	Async     bool                  `json:"async"`
	Namespace string                `json:"namespace"`
	Caller    *struct {
		Type string `json:"type"`
	} `json:"caller"`
}

func (item *responsesStreamItem) validate() error {
	switch item.Type {
	case "message":
		if item.Role != "assistant" || item.Phase != "" {
			return unsupported("responses stream message role or phase")
		}
		if item.Content == nil || item.CallID != "" || item.Name != "" || item.Arguments != nil {
			return invalidResponsesStream("invalid message item")
		}
	case "function_call":
		if item.Async || item.Namespace != "" || (item.Caller != nil && item.Caller.Type != "direct") {
			return unsupported("responses stream function call context")
		}
		if item.CallID == "" || item.Name == "" || item.Arguments == nil || item.Role != "" || item.Content != nil {
			return invalidResponsesStream("invalid function call item")
		}
	default:
		return unsupported("responses stream output item type")
	}
	if item.ID == "" {
		return invalidResponsesStream("missing item ID")
	}
	return nil
}

type responsesStreamSnapshot struct {
	ID         string                `json:"id"`
	Object     string                `json:"object"`
	Model      string                `json:"model"`
	Status     string                `json:"status"`
	Output     []responsesStreamItem `json:"output"`
	Error      json.RawMessage       `json:"error"`
	ToolUsage  json.RawMessage       `json:"tool_usage"`
	Incomplete *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *struct {
		responsesUsage
		InputDetails struct {
			Cached     int `json:"cached_tokens"`
			CacheWrite int `json:"cache_write_tokens"`
			Audio      int `json:"audio_tokens"`
			Retention  struct {
				TTL12h int `json:"ttl_12h_tokens"`
				TTL30m int `json:"ttl_30m_tokens"`
			} `json:"cache_write_tokens_details"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

type responsesStreamEvent struct {
	Type         string                   `json:"type"`
	Sequence     *int64                   `json:"sequence_number"`
	OutputIndex  *int                     `json:"output_index"`
	ContentIndex *int                     `json:"content_index"`
	ItemID       string                   `json:"item_id"`
	Item         *responsesStreamItem     `json:"item"`
	Part         *responsesStreamPart     `json:"part"`
	Delta        *string                  `json:"delta"`
	Text         *string                  `json:"text"`
	Arguments    *string                  `json:"arguments"`
	Name         string                   `json:"name"`
	Logprobs     []json.RawMessage        `json:"logprobs"`
	Response     *responsesStreamSnapshot `json:"response"`
}

func invalidResponsesStream(reason string) error {
	return fmt.Errorf("convert: invalid responses stream: %s", reason)
}

type responsesParsedItem struct {
	id, kind, status string
	callID, name     string
	toolIndex        int
	args             strings.Builder
	argsDone         bool
	parts            []*responsesParsedPart
}

type responsesParsedPart struct {
	text               strings.Builder
	textDone, partDone bool
}

type responsesStreamParser struct {
	responseID, model       string
	sequence                int64
	inProgress, done        bool
	items                   []*responsesParsedItem
	itemIDs, callIDs        map[string]struct{}
	lastOutput, lastContent int // DeltaText flattens ordered text parts.
	budget                  responsesStreamBudget
}

func newResponsesStreamParser() StreamParser {
	return &responsesStreamParser{
		sequence: -1, lastOutput: -1,
		itemIDs: make(map[string]struct{}), callIDs: make(map[string]struct{}),
	}
}

func (p *responsesStreamParser) Done() bool { return p.done }

func (p *responsesStreamParser) Parse(payload []byte) ([]Delta, error) {
	if p.done {
		return nil, invalidResponsesStream("event after termination")
	}
	if len(payload) > responsesStreamMaxFrame {
		return nil, unsupported("responses stream frame exceeds limit")
	}
	var event responsesStreamEvent
	if !utf8.Valid(payload) || json.Unmarshal(payload, &event) != nil || event.Sequence == nil || *event.Sequence <= p.sequence {
		return nil, invalidResponsesStream("invalid event or sequence number")
	}
	p.sequence = *event.Sequence
	if len(event.Logprobs) != 0 {
		return nil, unsupported("responses stream log probabilities")
	}
	if event.Type == "error" {
		p.terminate()
		return nil, fmt.Errorf("convert: responses upstream stream error")
	}
	if event.Type == "response.failed" {
		if err := p.checkSnapshot(event.Response, "failed"); err != nil {
			return nil, err
		}
		p.terminate()
		return nil, fmt.Errorf("convert: responses upstream stream failed")
	}
	if event.Type == "response.created" || event.Type == "response.in_progress" {
		return nil, p.start(event)
	}
	if p.responseID == "" {
		return nil, invalidResponsesStream("missing response.created")
	}
	switch event.Type {
	case "response.output_item.added":
		return p.addItem(event)
	case "response.output_item.done":
		item, err := p.item(event)
		if err != nil {
			return nil, err
		}
		if err := item.match(event.Item); err != nil {
			return nil, err
		}
		item.status = event.Item.finalStatus()
		return nil, nil
	case "response.content_part.added", "response.content_part.done", "response.output_text.delta", "response.output_text.done":
		return p.textEvent(event)
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		return p.argumentsEvent(event)
	case "response.completed", "response.incomplete":
		return p.finish(event)
	default:
		return nil, unsupported("responses stream event type")
	}
}

func (p *responsesStreamParser) checkSnapshot(snap *responsesStreamSnapshot, status string) error {
	if snap == nil || snap.ID == "" || (p.responseID != "" && p.responseID != snap.ID) ||
		(p.model != "" && snap.Model != "" && p.model != snap.Model) ||
		(snap.Object != "" && snap.Object != "response") || snap.Status != status || snap.Output == nil {
		return invalidResponsesStream("response snapshot mismatch")
	}
	return nil
}

func (p *responsesStreamParser) start(event responsesStreamEvent) error {
	snap := event.Response
	if err := p.checkSnapshot(snap, "in_progress"); err != nil {
		return err
	}
	if len(snap.Output) != 0 || snap.Usage != nil || snap.Incomplete != nil || !isNull(snap.Error) || !isNull(snap.ToolUsage) {
		return unsupported("responses stream initial snapshot with output or accounting")
	}
	if event.Type == "response.in_progress" {
		if p.responseID == "" || p.inProgress || len(p.items) != 0 {
			return invalidResponsesStream("unexpected response.in_progress")
		}
		p.inProgress = true
		return nil
	}
	if p.responseID != "" {
		return invalidResponsesStream("duplicate response.created")
	}
	if err := p.budget.add(len(snap.ID)+len(snap.Model), 0); err != nil {
		return err
	}
	p.responseID, p.model = snap.ID, snap.Model
	return nil
}

func (p *responsesStreamParser) addItem(event responsesStreamEvent) ([]Delta, error) {
	item := event.Item
	if event.OutputIndex == nil || *event.OutputIndex != len(p.items) || item == nil {
		return nil, invalidResponsesStream("invalid item addition")
	}
	if err := item.validate(); err != nil {
		return nil, err
	}
	if (item.Status != "in_progress" && !(item.Type == "function_call" && item.Status == "")) || len(item.Content) != 0 {
		return nil, invalidResponsesStream("invalid initial item state")
	}
	if _, exists := p.itemIDs[item.ID]; exists {
		return nil, invalidResponsesStream("duplicate item ID")
	}
	if _, exists := p.callIDs[item.CallID]; exists {
		return nil, invalidResponsesStream("duplicate call ID")
	}
	bytes := len(item.ID) + len(item.CallID) + len(item.Name)
	if item.Arguments != nil {
		bytes += len(*item.Arguments)
	}
	if err := p.budget.add(bytes, 1); err != nil {
		return nil, err
	}
	state := &responsesParsedItem{id: item.ID, kind: item.Type, callID: item.CallID, name: item.Name}
	p.itemIDs[item.ID] = struct{}{}
	p.items = append(p.items, state)
	if item.Type == "message" {
		return nil, nil
	}
	state.toolIndex = len(p.callIDs)
	p.callIDs[item.CallID] = struct{}{}
	out := []Delta{{Kind: DeltaToolStart, Index: state.toolIndex, ID: item.CallID, Name: item.Name}}
	if *item.Arguments != "" {
		state.args.WriteString(*item.Arguments)
		out = append(out, Delta{Kind: DeltaToolArgs, Index: state.toolIndex, Args: *item.Arguments})
	}
	return out, nil
}

func (p *responsesStreamParser) item(event responsesStreamEvent) (*responsesParsedItem, error) {
	if event.OutputIndex == nil || *event.OutputIndex < 0 || *event.OutputIndex >= len(p.items) {
		return nil, invalidResponsesStream("unknown output index")
	}
	id := event.ItemID
	if event.Item != nil && event.Type == "response.output_item.done" {
		id = event.Item.ID
	}
	item := p.items[*event.OutputIndex]
	if item.id != id || item.status != "" {
		return nil, invalidResponsesStream("item ID or state mismatch")
	}
	return item, nil
}

func (p *responsesStreamParser) textEvent(event responsesStreamEvent) ([]Delta, error) {
	item, err := p.item(event)
	if err != nil {
		return nil, err
	}
	if item.kind != "message" || event.ContentIndex == nil || *event.ContentIndex < 0 {
		return nil, invalidResponsesStream("invalid text content index")
	}
	index := *event.ContentIndex
	if event.Type == "response.content_part.added" {
		if index != len(item.parts) || event.Part == nil {
			return nil, invalidResponsesStream("invalid content part addition")
		}
		if err := event.Part.validate(); err != nil {
			return nil, err
		}
		part := &responsesParsedPart{}
		out, err := p.appendText(part, *event.OutputIndex, index, *event.Part.Text, 1)
		if err != nil {
			return nil, err
		}
		item.parts = append(item.parts, part)
		return out, nil
	}
	if index >= len(item.parts) || item.parts[index].partDone {
		return nil, invalidResponsesStream("missing or already closed content part")
	}
	part := item.parts[index]
	switch event.Type {
	case "response.output_text.delta":
		if part.textDone || event.Delta == nil {
			return nil, invalidResponsesStream("unexpected text delta")
		}
		return p.appendText(part, *event.OutputIndex, index, *event.Delta, 0)
	case "response.output_text.done":
		if part.textDone || event.Text == nil || *event.Text != part.text.String() {
			return nil, invalidResponsesStream("final text mismatch")
		}
		part.textDone = true
	case "response.content_part.done":
		if !part.textDone || event.Part == nil {
			return nil, invalidResponsesStream("unexpected content part completion")
		}
		if err := event.Part.validate(); err != nil {
			return nil, err
		}
		if *event.Part.Text != part.text.String() {
			return nil, invalidResponsesStream("final content part mismatch")
		}
		part.partDone = true
	}
	return nil, nil
}

func (p *responsesStreamParser) appendText(part *responsesParsedPart, output, content int, text string, slots int) ([]Delta, error) {
	if text != "" && (output < p.lastOutput || (output == p.lastOutput && content < p.lastContent)) {
		return nil, unsupported("responses stream interleaved text parts")
	}
	if err := p.budget.add(len(text), slots); err != nil {
		return nil, err
	}
	if text == "" {
		return nil, nil
	}
	p.lastOutput, p.lastContent = output, content
	part.text.WriteString(text)
	return []Delta{{Kind: DeltaText, Text: text}}, nil
}

func (p *responsesStreamParser) argumentsEvent(event responsesStreamEvent) ([]Delta, error) {
	item, err := p.item(event)
	if err != nil {
		return nil, err
	}
	if item.kind != "function_call" || item.argsDone || (event.Name != "" && event.Name != item.name) {
		return nil, invalidResponsesStream("function arguments item or state mismatch")
	}
	if event.Type == "response.function_call_arguments.done" {
		if event.Arguments == nil || *event.Arguments != item.args.String() {
			return nil, invalidResponsesStream("final function arguments mismatch")
		}
		item.argsDone = true
		return nil, nil
	}
	if event.Delta == nil {
		return nil, invalidResponsesStream("missing function argument delta")
	}
	if *event.Delta == "" {
		return nil, nil
	}
	if err := p.budget.add(len(*event.Delta), 0); err != nil {
		return nil, err
	}
	item.args.WriteString(*event.Delta)
	return []Delta{{Kind: DeltaToolArgs, Index: item.toolIndex, Args: *event.Delta}}, nil
}

func (item *responsesStreamItem) finalStatus() string {
	if item.Type == "function_call" && item.Status == "" {
		return "completed"
	}
	return item.Status
}

func (item *responsesParsedItem) match(snapshot *responsesStreamItem) error {
	if snapshot == nil || item.id != snapshot.ID || item.kind != snapshot.Type || item.callID != snapshot.CallID || item.name != snapshot.Name {
		return invalidResponsesStream("output item snapshot identity mismatch")
	}
	if err := snapshot.validate(); err != nil {
		return err
	}
	status := snapshot.finalStatus()
	if (status != "completed" && status != "incomplete") || (item.status != "" && item.status != status) {
		return invalidResponsesStream("output item snapshot status mismatch")
	}
	if item.kind == "function_call" {
		if *snapshot.Arguments != item.args.String() || (status == "completed" && !item.argsDone) {
			return invalidResponsesStream("output item arguments mismatch")
		}
		if status == "completed" && !object(json.RawMessage(*snapshot.Arguments)) {
			return unsupported("responses stream completed arguments must be a JSON object")
		}
		return nil
	}
	if len(item.parts) != len(snapshot.Content) {
		return invalidResponsesStream("output item content count mismatch")
	}
	for i := range snapshot.Content {
		part := &snapshot.Content[i]
		if err := part.validate(); err != nil {
			return err
		}
		if *part.Text != item.parts[i].text.String() || (status == "completed" && !item.parts[i].partDone) {
			return invalidResponsesStream("output item content mismatch")
		}
	}
	return nil
}

func (p *responsesStreamParser) finish(event responsesStreamEvent) ([]Delta, error) {
	status := strings.TrimPrefix(event.Type, "response.")
	snap := event.Response
	if err := p.checkSnapshot(snap, status); err != nil {
		return nil, err
	}
	if !isNull(snap.Error) || len(snap.Output) != len(p.items) {
		return nil, invalidResponsesStream("terminal response snapshot mismatch")
	}
	if !isNull(snap.ToolUsage) {
		return nil, unsupported("responses stream hosted tool usage")
	}
	finish := finishStop
	if status == "incomplete" {
		if snap.Incomplete == nil {
			return nil, invalidResponsesStream("missing response incomplete reason")
		}
		switch snap.Incomplete.Reason {
		case "max_output_tokens":
			finish = finishLength
		case "content_filter":
			finish = finishFilter
		default:
			return nil, unsupported("responses stream incomplete reason")
		}
	} else {
		if snap.Incomplete != nil {
			return nil, invalidResponsesStream("unexpected response incomplete reason")
		}
		if len(p.callIDs) != 0 {
			finish = finishTool
		}
	}
	for i, item := range p.items {
		final := &snap.Output[i]
		if (status == "completed" && item.status != "completed") || (item.status == "" && final.finalStatus() != "incomplete") {
			return nil, invalidResponsesStream("terminal response has unfinished item")
		}
		if err := item.match(final); err != nil {
			return nil, err
		}
	}
	var out []Delta
	if snap.Usage != nil {
		u := snap.Usage
		if u.Input == nil || u.Output == nil || u.Total == nil {
			return nil, invalidResponsesStream("missing usage counts")
		}
		if u.InputDetails.Audio != 0 || u.InputDetails.Retention.TTL12h != 0 || u.InputDetails.Retention.TTL30m != 0 || u.OutputDetails.hasExtra() {
			return nil, unsupported("responses stream usage details")
		}
		usage := &Usage{
			InputTokens: *u.Input, OutputTokens: *u.Output, CachedInputTokens: u.InputDetails.Cached,
			CacheWriteInputTokens: u.InputDetails.CacheWrite, ReasoningTokens: u.OutputDetails.Reasoning,
		}
		if !validResponsesStreamUsage(*usage) || *u.Total != usage.InputTokens+usage.OutputTokens {
			return nil, invalidResponsesStream("inconsistent usage counts")
		}
		out = append(out, Delta{Kind: DeltaUsage, Usage: usage})
	}
	p.terminate()
	return append(out, Delta{Kind: DeltaFinish, Finish: finish}), nil
}

func (p *responsesStreamParser) terminate() {
	p.done = true
	p.items, p.itemIDs, p.callIDs = nil, nil, nil
}

func validResponsesStreamUsage(u Usage) bool {
	return u.InputTokens >= 0 && u.OutputTokens >= 0 && u.InputTokens <= math.MaxInt-u.OutputTokens &&
		u.CachedInputTokens >= 0 && u.CachedInputTokens <= u.InputTokens &&
		u.CacheWriteInputTokens >= 0 && u.CacheWriteInputTokens <= u.InputTokens-u.CachedInputTokens &&
		u.ReasoningTokens >= 0 && u.ReasoningTokens <= u.OutputTokens
}

type responsesWrittenItem struct {
	id, callID, name, status string
	body                     strings.Builder // Text for a message, arguments for a function call.
}

func responsesTextPart(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
}

func (item *responsesWrittenItem) snapshot() map[string]any {
	if item.callID != "" {
		return map[string]any{"type": "function_call", "id": item.id, "call_id": item.callID,
			"name": item.name, "arguments": item.body.String(), "status": item.status}
	}
	content := []any{}
	if item.status != "in_progress" {
		content = append(content, responsesTextPart(item.body.String()))
	}
	return map[string]any{"type": "message", "id": item.id, "role": "assistant", "status": item.status, "content": content}
}

type responsesStreamWriter struct {
	meta      StreamMeta
	idSuffix  string
	created   int64
	sequence  int64
	closed    bool
	items     []*responsesWrittenItem
	openText  int
	tools     streamToolBuffer
	toolItems map[int]int
	callIDs   map[string]struct{}
	finish    string
	usage     *Usage
	budget    responsesStreamBudget
}

func newResponsesStreamWriter(meta StreamMeta) StreamWriter {
	suffix := rand.Text()
	if meta.ID == "" {
		meta.ID = "resp_" + suffix
	}
	return &responsesStreamWriter{
		meta: meta, idSuffix: suffix, created: time.Now().Unix(), openText: -1,
		callIDs: make(map[string]struct{}),
	}
}

type responsesStreamFrames struct {
	writer *responsesStreamWriter
	frames [][]byte
	err    error
}

func (out *responsesStreamFrames) add(event string, fields map[string]any) {
	if out.err != nil {
		return
	}
	fields["type"], fields["sequence_number"] = event, out.writer.sequence
	frame, err := messagesFrame(event, fields)
	if err != nil {
		out.err = err
		return
	}
	out.writer.sequence++
	out.frames = append(out.frames, frame)
}

func (w *responsesStreamWriter) snapshot(status, reason string, output []any) map[string]any {
	var incomplete, usage, completed any
	if reason != "" {
		incomplete = map[string]any{"reason": reason}
	}
	if status != "in_progress" && w.usage != nil {
		u := w.usage
		usage = map[string]any{
			"input_tokens": u.InputTokens, "output_tokens": u.OutputTokens, "total_tokens": u.InputTokens + u.OutputTokens,
			"input_tokens_details":  map[string]int{"cached_tokens": u.CachedInputTokens, "cache_write_tokens": u.CacheWriteInputTokens},
			"output_tokens_details": map[string]int{"reasoning_tokens": u.ReasoningTokens},
		}
	}
	if status == "completed" {
		completed = time.Now().Unix()
	}
	return map[string]any{
		"id": w.meta.ID, "object": "response", "model": w.meta.Model, "created_at": w.created, "completed_at": completed,
		"status": status, "error": nil, "incomplete_details": incomplete, "output": output, "usage": usage,
		"parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{},
	}
}

func (w *responsesStreamWriter) start(out *responsesStreamFrames) error {
	if w.sequence == 0 {
		if !utf8.ValidString(w.meta.ID) || !utf8.ValidString(w.meta.Model) {
			return invalidResponsesStream("invalid response metadata")
		}
		if err := w.budget.add(len(w.meta.ID)+len(w.meta.Model), 0); err != nil {
			return err
		}
		response := w.snapshot("in_progress", "", []any{})
		out.add("response.created", map[string]any{"response": response})
		out.add("response.in_progress", map[string]any{"response": response})
	}
	return out.err
}

func (w *responsesStreamWriter) addItem(out *responsesStreamFrames, id, callID, name string) int {
	index := len(w.items)
	item := &responsesWrittenItem{id: id, callID: callID, name: name, status: "in_progress"}
	w.items = append(w.items, item)
	out.add("response.output_item.added", map[string]any{"output_index": index, "item": item.snapshot()})
	return index
}

func (w *responsesStreamWriter) endText(out *responsesStreamFrames, status string) {
	if w.openText < 0 {
		return
	}
	index := w.openText
	item := w.items[index]
	out.add("response.output_text.done", map[string]any{
		"item_id": item.id, "output_index": index, "content_index": 0, "text": item.body.String(), "logprobs": []any{},
	})
	out.add("response.content_part.done", map[string]any{
		"item_id": item.id, "output_index": index, "content_index": 0, "part": responsesTextPart(item.body.String()),
	})
	item.status = status
	out.add("response.output_item.done", map[string]any{"output_index": index, "item": item.snapshot()})
	w.openText = -1
}

func (w *responsesStreamWriter) Write(delta Delta) ([][]byte, error) {
	if w.closed || (w.finish != "" && delta.Kind != DeltaUsage) {
		return nil, invalidResponsesStream("delta after finish")
	}
	out := &responsesStreamFrames{writer: w}
	switch delta.Kind {
	case DeltaText:
		if err := w.writeText(out, delta.Text); err != nil {
			return nil, err
		}
	case DeltaToolStart:
		if err := w.endTextForTool(out); err != nil {
			return nil, err
		}
		if err := w.writeToolStart(out, delta); err != nil {
			return nil, err
		}
		if err := w.tools.add(delta); err != nil {
			return nil, err
		}
	case DeltaToolArgs:
		if err := w.writeToolArgs(out, delta); err != nil {
			return nil, err
		}
		if err := w.tools.add(delta); err != nil {
			return nil, err
		}
	case DeltaUsage:
		if delta.Usage != nil {
			if w.usage == nil {
				w.usage = &Usage{}
			}
			w.usage.Merge(delta.Usage)
		}
	case DeltaFinish:
		switch delta.Finish {
		case finishStop, finishTool, finishLength, finishFilter:
			w.finish = delta.Finish
		default:
			return nil, unsupported("finish reason for responses stream")
		}
	default:
		return nil, unsupported("responses stream delta kind")
	}
	return out.frames, out.err
}

func (w *responsesStreamWriter) writeText(out *responsesStreamFrames, text string) error {
	if text == "" {
		return nil
	}
	if !utf8.ValidString(text) {
		return invalidResponsesStream("invalid text UTF-8")
	}
	id, slots := "", 0
	if w.openText < 0 {
		id = fmt.Sprintf("msg_%s_%d", w.idSuffix, len(w.items))
		slots = 2
	}
	if err := w.budget.add(len(text)+len(id), slots); err != nil {
		return err
	}
	if err := w.start(out); err != nil {
		return err
	}
	if w.openText < 0 {
		w.openText = w.addItem(out, id, "", "")
		out.add("response.content_part.added", map[string]any{
			"item_id": id, "output_index": w.openText, "content_index": 0, "part": responsesTextPart(""),
		})
	}
	item := w.items[w.openText]
	item.body.WriteString(text)
	out.add("response.output_text.delta", map[string]any{
		"item_id": item.id, "output_index": w.openText, "content_index": 0, "delta": text, "logprobs": []any{},
	})
	return out.err
}

func (w *responsesStreamWriter) endTextForTool(out *responsesStreamFrames) error {
	w.endText(out, "completed")
	return out.err
}

func (w *responsesStreamWriter) toolIndexes() map[int]int {
	if w.toolItems == nil {
		w.toolItems = make(map[int]int)
	}
	return w.toolItems
}

func (w *responsesStreamWriter) writeToolArgs(out *responsesStreamFrames, delta Delta) error {
	index, ok := w.toolIndexes()[delta.Index]
	if !ok || !utf8.ValidString(delta.Args) {
		return invalidResponsesStream("tool arguments without a started call")
	}
	if err := w.budget.add(len(delta.Args), 0); err != nil {
		return err
	}
	item := w.items[index]
	item.body.WriteString(delta.Args)
	out.add("response.function_call_arguments.delta", map[string]any{"item_id": item.id, "output_index": index, "delta": delta.Args})
	return out.err
}

func (w *responsesStreamWriter) writeToolStart(out *responsesStreamFrames, delta Delta) error {
	_, callUsed := w.callIDs[delta.ID]
	if delta.Index < 0 || delta.ID == "" || delta.Name == "" || callUsed ||
		!utf8.ValidString(delta.ID) || !utf8.ValidString(delta.Name) {
		return invalidResponsesStream("invalid or duplicate tool call")
	}
	id := fmt.Sprintf("fc_%s_%d", w.idSuffix, len(w.items))
	if err := w.budget.add(len(id)+len(delta.ID)+len(delta.Name), 1); err != nil {
		return err
	}
	if err := w.start(out); err != nil {
		return err
	}
	w.endText(out, "completed")
	w.toolIndexes()[delta.Index] = w.addItem(out, id, delta.ID, delta.Name)
	w.callIDs[delta.ID] = struct{}{}
	return out.err
}

func (w *responsesStreamWriter) Close() ([][]byte, error) {
	if w.closed {
		return nil, invalidResponsesStream("writer already closed")
	}
	status, reason := "completed", ""
	switch w.finish {
	case finishLength:
		status, reason = "incomplete", "max_output_tokens"
	case finishFilter:
		status, reason = "incomplete", "content_filter"
	case finishStop, finishTool:
		if (w.finish == finishTool) != (len(w.tools.calls) != 0) {
			return nil, invalidResponsesStream("finish reason conflicts with tool calls")
		}
	}
	if w.usage != nil && !validResponsesStreamUsage(*w.usage) {
		return nil, invalidResponsesStream("inconsistent usage counts")
	}
	if status == "completed" {
		for _, item := range w.items {
			if item.callID != "" && !object(json.RawMessage(item.body.String())) {
				return nil, unsupported("responses stream completed arguments must be a JSON object")
			}
		}
	}
	out := &responsesStreamFrames{writer: w}
	if err := w.start(out); err != nil {
		return nil, err
	}
	w.endText(out, status)
	items := make([]any, 0, len(w.items))
	for index, item := range w.items {
		if item.callID != "" {
			if status == "completed" {
				out.add("response.function_call_arguments.done", map[string]any{
					"item_id": item.id, "output_index": index, "arguments": item.body.String(),
				})
			}
			item.status = status
			out.add("response.output_item.done", map[string]any{"output_index": index, "item": item.snapshot()})
		}
		items = append(items, item.snapshot())
	}
	out.add("response."+status, map[string]any{"response": w.snapshot(status, reason, items)})
	w.closed = true
	w.items, w.toolItems, w.callIDs = nil, nil, nil
	w.tools = streamToolBuffer{}
	return out.frames, out.err
}
