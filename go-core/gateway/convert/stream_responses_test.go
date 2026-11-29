package convert

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Synthetic payloads follow the OpenAI API's generated Responses event types.
// They are independent of the writer so both sides cannot agree on a bad wire field.
const responseStreamCreate = `"type":"response.created","response":{"id":"resp_test","object":"response","model":"model_test","status":"in_progress","output":[],"usage":null}`

const responseStreamMessageStart = `"type":"response.output_item.added","output_index":0,"item":{"id":"msg_test","type":"message","role":"assistant","status":"in_progress","content":[]}`

const responseStreamPartStart = `"type":"response.content_part.added","output_index":0,"item_id":"msg_test","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}`

const responseStreamText = `"type":"response.output_text.delta","output_index":0,"item_id":"msg_test","content_index":0,"delta":"你好","logprobs":[]`

const responseStreamToolStart = `"type":"response.output_item.added","output_index":1,"item":{"id":"fc_test","type":"function_call","status":"in_progress","call_id":"call_test","name":"lookup","arguments":""}`

const responseStreamToolArgs = `"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_test","delta":"{\"q\":"`

func parseResponsesTestEvents(t *testing.T, parser StreamParser, events []string) []Delta {
	t.Helper()
	var deltas []Delta
	for i, event := range events {
		pieces, err := parser.Parse(responsesTestPayload(i, event))
		if err != nil {
			t.Fatalf("event %d (%s): %v", i, event, err)
		}
		deltas = append(deltas, pieces...)
	}
	return deltas
}

func responsesTestPayload(index int, event string) []byte {
	return fmt.Appendf(nil, `{"sequence_number":%d,%s}`, index, event)
}

func TestResponsesStreamParserTextAndFunction(t *testing.T) {
	const message = `{"id":"msg_test","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"你好!","annotations":[]}]}`
	const call = `{"id":"fc_test","type":"function_call","status":"completed","call_id":"call_test","name":"lookup","arguments":"{\"q\":1}"}`
	const otherCall = `{"id":"fc_other","type":"function_call","status":"completed","call_id":"call_other","name":"other","arguments":"{}"}`
	const usage = `{"input_tokens":8,"output_tokens":5,"total_tokens":13,"input_tokens_details":{"cached_tokens":3,"cache_write_tokens":1},"output_tokens_details":{"reasoning_tokens":2}}`

	parser := newResponsesStreamParser()
	events := []string{
		responseStreamCreate,
		`"type":"response.in_progress","response":{"id":"resp_test","status":"in_progress","output":[]}`,
		responseStreamMessageStart, responseStreamPartStart, responseStreamText,
	}
	first := parseResponsesTestEvents(t, parser, events)
	if want := []Delta{{Kind: DeltaText, Text: "你好"}}; !reflect.DeepEqual(first, want) || parser.Done() {
		t.Fatalf("incremental text = %+v, done = %v", first, parser.Done())
	}
	tail := []string{
		`"type":"response.output_text.delta","output_index":0,"item_id":"msg_test","content_index":0,"delta":"!","logprobs":[]`,
		`"type":"response.output_text.done","output_index":0,"item_id":"msg_test","content_index":0,"text":"你好!","logprobs":[]`,
		`"type":"response.content_part.done","output_index":0,"item_id":"msg_test","content_index":0,"part":{"type":"output_text","text":"你好!","annotations":[]}`,
		`"type":"response.output_item.done","output_index":0,"item":` + message,
		responseStreamToolStart, responseStreamToolArgs,
		`"type":"response.output_item.added","output_index":2,"item":{"id":"fc_other","type":"function_call","status":"in_progress","call_id":"call_other","name":"other","arguments":""}`,
		`"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fc_other","delta":"{}"`,
		`"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_test","delta":"1}"`,
		`"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc_test","arguments":"{\"q\":1}"`,
		`"type":"response.output_item.done","output_index":1,"item":` + call,
		`"type":"response.function_call_arguments.done","output_index":2,"item_id":"fc_other","arguments":"{}"`,
		`"type":"response.output_item.done","output_index":2,"item":` + otherCall,
		`"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[` + message + "," + call + "," + otherCall + `],"usage":` + usage + `}`,
	}
	var got []Delta
	for i, event := range tail {
		pieces, err := parser.Parse(responsesTestPayload(len(events)+i, event))
		if err != nil {
			t.Fatalf("event %d (%s): %v", i, event, err)
		}
		got = append(got, pieces...)
		if parser.Done() != (i == len(tail)-1) {
			t.Fatalf("unexpected terminal state at event %d", i)
		}
	}
	want := []Delta{
		{Kind: DeltaText, Text: "!"},
		{Kind: DeltaToolStart, Index: 0, ID: "call_test", Name: "lookup"},
		{Kind: DeltaToolArgs, Index: 0, Args: `{"q":`},
		{Kind: DeltaToolStart, Index: 1, ID: "call_other", Name: "other"},
		{Kind: DeltaToolArgs, Index: 1, Args: "{}"},
		{Kind: DeltaToolArgs, Index: 0, Args: "1}"},
		{Kind: DeltaUsage, Usage: &Usage{InputTokens: 8, OutputTokens: 5, CachedInputTokens: 3, CacheWriteInputTokens: 1, ReasoningTokens: 2}},
		{Kind: DeltaFinish, Finish: finishTool},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deltas = %+v, want %+v", got, want)
	}
	if _, err := parser.Parse(responsesTestPayload(99, responseStreamCreate)); err == nil {
		t.Fatal("accepted event after terminal response")
	}
}

func TestResponsesStreamParserIncomplete(t *testing.T) {
	for reason, finish := range map[string]string{"max_output_tokens": finishLength, "content_filter": finishFilter} {
		t.Run(reason, func(t *testing.T) {
			parser := newResponsesStreamParser()
			events := []string{responseStreamCreate, responseStreamMessageStart, responseStreamPartStart, responseStreamText,
				`"type":"response.incomplete","response":{"id":"resp_test","status":"incomplete","output":[{"id":"msg_test","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"你好","annotations":[]}]}],"incomplete_details":{"reason":"` + reason + `"},"usage":null}`,
			}
			got := parseResponsesTestEvents(t, parser, events)
			want := []Delta{{Kind: DeltaText, Text: "你好"}, {Kind: DeltaFinish, Finish: finish}}
			if !reflect.DeepEqual(got, want) || !parser.Done() {
				t.Fatalf("incomplete deltas = %+v, done = %v", got, parser.Done())
			}
		})
	}
}

func TestResponsesStreamParserFailures(t *testing.T) {
	for _, event := range []string{
		`"type":"error","message":"private upstream diagnostic","code":"server_error","param":null`,
		`"type":"response.failed","response":{"id":"resp_test","status":"failed","output":[],"error":{"code":"server_error","message":"private upstream diagnostic"}}`,
	} {
		p := newResponsesStreamParser()
		parseResponsesTestEvents(t, p, []string{responseStreamCreate})
		deltas, err := p.Parse(responsesTestPayload(1, event))
		if err == nil || !p.Done() || len(deltas) != 0 || strings.Contains(err.Error(), "private upstream diagnostic") {
			t.Fatalf("failure returned deltas %+v, done %v, error %v", deltas, p.Done(), err)
		}
	}
}

func TestResponsesStreamParserRejectsMismatches(t *testing.T) {
	message := []string{responseStreamCreate, responseStreamMessageStart}
	text := append(append([]string{}, message...), responseStreamPartStart, responseStreamText)
	call := append(append([]string{}, text...), responseStreamToolStart, responseStreamToolArgs)
	const textDone = `"type":"response.output_text.done","output_index":0,"item_id":"msg_test","content_index":0,"text":"你好","logprobs":[]`
	for _, tc := range []struct {
		name, event string
		prefix      []string
		unsupported bool
	}{
		{"missing created", responseStreamMessageStart, nil, false},
		{"duplicate response", responseStreamCreate, message, false},
		{"duplicate item ID", strings.Replace(responseStreamMessageStart, `"output_index":0`, `"output_index":1`, 1), message, false},
		{"unknown output index", strings.Replace(responseStreamText, `"output_index":0`, `"output_index":1`, 1), text, false},
		{"wrong item ID", strings.Replace(responseStreamText, "msg_test", "msg_other", 1), text, false},
		{"missing content index", strings.Replace(responseStreamText, `"content_index":0,`, "", 1), text, false},
		{"delta before part start", responseStreamText, message, false},
		{"wrong final text", strings.Replace(textDone, "你好", "other", 1), text, false},
		{"delta after text done", responseStreamText, append(append([]string{}, text...), textDone), false},
		{"wrong final arguments", `"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc_test","arguments":"{}"`, call, false},
		{"wrong final argument name", `"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc_test","name":"other","arguments":"{\"q\":"`, call, false},
		{"wrong terminal response ID", `"type":"response.completed","response":{"id":"resp_other","status":"completed","output":[]}`, message[:1], false},
		{"wrong terminal model", `"type":"response.completed","response":{"id":"resp_test","model":"model_other","status":"completed","output":[]}`, message[:1], false},
		{"terminal drops streamed item", `"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[]}`, text, false},
		{"incomplete introduces unseen text", `"type":"response.incomplete","response":{"id":"resp_test","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"msg_test","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"你好 extra"}]}]}`, text, false},
		{"inconsistent usage", `"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":4}}`, message[:1], false},
		{"unrepresentable cache retention", `"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":0,"total_tokens":1,"input_tokens_details":{"cache_write_tokens":1,"cache_write_tokens_details":{"ttl_12h_tokens":1}}}}`, message[:1], true},
		{"refusal event", `"type":"response.refusal.delta","output_index":0,"item_id":"msg_test","content_index":0,"delta":"blocked"`, text, true},
		{"annotations", `"type":"response.content_part.added","output_index":0,"item_id":"msg_test","content_index":0,"part":{"type":"output_text","text":"","annotations":[{"type":"url_citation"}]}`, message, true},
		{"logprobs", strings.Replace(responseStreamText, `"logprobs":[]`, `"logprobs":[{"token":"hi","logprob":0}]`, 1), text, true},
		{"reasoning item", `"type":"response.output_item.added","output_index":0,"item":{"id":"rs_test","type":"reasoning","summary":[]}`, message[:1], true},
		{"new incomplete reason", `"type":"response.incomplete","response":{"id":"resp_test","status":"incomplete","output":[],"incomplete_details":{"reason":"steered"}}`, message[:1], true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newResponsesStreamParser()
			parseResponsesTestEvents(t, p, tc.prefix)
			deltas, err := p.Parse(responsesTestPayload(len(tc.prefix), tc.event))
			if err == nil || p.Done() || len(deltas) != 0 || errors.Is(err, ErrUnsupported) != tc.unsupported {
				t.Fatalf("deltas %+v, done %v, error %v", deltas, p.Done(), err)
			}
		})
	}
	t.Run("repeated sequence", func(t *testing.T) {
		p := newResponsesStreamParser()
		parseResponsesTestEvents(t, p, message)
		if _, err := p.Parse(responsesTestPayload(1, responseStreamPartStart)); err == nil {
			t.Fatal("accepted repeated sequence number")
		}
	})
	t.Run("interleaved text parts", func(t *testing.T) {
		p := newResponsesStreamParser()
		prefix := append(append([]string{}, text...),
			strings.Replace(responseStreamPartStart, `"content_index":0`, `"content_index":1`, 1),
			strings.Replace(responseStreamText, `"content_index":0`, `"content_index":1`, 1))
		parseResponsesTestEvents(t, p, prefix)
		if _, err := p.Parse(responsesTestPayload(len(prefix), responseStreamText)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("interleaved text: %v", err)
		}
	})
}

func writeResponsesTestDelta(t *testing.T, w StreamWriter, d Delta) [][]byte {
	t.Helper()
	frames, err := w.Write(d)
	if err != nil {
		t.Fatalf("write %+v: %v", d, err)
	}
	return frames
}

func decodeResponsesTestFrame(t *testing.T, frame []byte, sequence int) (string, []byte, map[string]any) {
	t.Helper()
	event, data, ok := strings.Cut(string(frame), "\ndata: ")
	if !ok || !strings.HasPrefix(event, "event: ") || !strings.HasSuffix(data, "\n\n") {
		t.Fatalf("not a complete named SSE frame: %q", frame)
	}
	kind := strings.TrimPrefix(event, "event: ")
	payload := []byte(strings.TrimSuffix(data, "\n\n"))
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil || decoded["type"] != kind || decoded["sequence_number"] != float64(sequence) {
		t.Fatalf("sequence %d: invalid event %q (%v)", sequence, frame, err)
	}
	return kind, payload, decoded
}

func TestResponsesStreamWriterOutput(t *testing.T) {
	w := newResponsesStreamWriter(StreamMeta{ID: "resp_test", Model: "model_test"})
	frames := writeResponsesTestDelta(t, w, Delta{Kind: DeltaText, Text: "α"})
	if len(frames) != 5 {
		t.Fatalf("first text yielded %d frames, want 5", len(frames))
	}
	_, _, first := decodeResponsesTestFrame(t, frames[0], 0)
	header := first["response"].(map[string]any)
	_, _, text := decodeResponsesTestFrame(t, frames[4], 4)
	if first["type"] != "response.created" || header["id"] != "resp_test" || header["usage"] != nil ||
		text["type"] != "response.output_text.delta" || text["delta"] != "α" {
		t.Fatalf("unexpected start or incremental text: %v / %v", first, text)
	}
	const callIndex = 4
	for _, d := range []Delta{
		{Kind: DeltaText, Text: "β"},
		{Kind: DeltaToolStart, Index: callIndex, ID: "call_test", Name: "lookup"},
		{Kind: DeltaToolArgs, Index: callIndex, Args: `{"q":`},
		{Kind: DeltaToolArgs, Index: callIndex, Args: "1}"},
		{Kind: DeltaFinish, Finish: finishTool},
		{Kind: DeltaUsage, Usage: &Usage{InputTokens: 10, CachedInputTokens: 3, CacheWriteInputTokens: 2}},
		{Kind: DeltaUsage, Usage: &Usage{OutputTokens: 5, ReasoningTokens: 2}},
	} {
		frames = append(frames, writeResponsesTestDelta(t, w, d)...)
	}
	tail, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	frames = append(frames, tail...)
	wantKinds := []string{
		"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added",
		"response.output_text.delta", "response.output_text.delta", "response.output_text.done", "response.content_part.done",
		"response.output_item.done", "response.output_item.added", "response.function_call_arguments.delta",
		"response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.done", "response.completed",
	}
	if len(frames) != len(wantKinds) {
		t.Fatalf("got %d frames, want %d", len(frames), len(wantKinds))
	}
	var bodies []map[string]any
	p := newResponsesStreamParser()
	for i, frame := range frames {
		kind, payload, decoded := decodeResponsesTestFrame(t, frame, i)
		if kind != wantKinds[i] {
			t.Fatalf("event %d = %s, want %s", i, kind, wantKinds[i])
		}
		if _, err := p.Parse(payload); err != nil {
			t.Fatalf("parser rejected generated event %d: %v", i, err)
		}
		bodies = append(bodies, decoded)
	}
	final := bodies[len(bodies)-1]["response"].(map[string]any)
	if !p.Done() || final["id"] != header["id"] || final["created_at"] != header["created_at"] || final["status"] != "completed" || final["model"] != "model_test" {
		t.Fatalf("inconsistent terminal response: %v", final)
	}
	items := final["output"].([]any)
	message, call := items[0].(map[string]any), items[1].(map[string]any)
	if !reflect.DeepEqual(items, []any{bodies[8]["item"], bodies[13]["item"]}) || message["id"] != text["item_id"] ||
		message["content"].([]any)[0].(map[string]any)["text"] != "αβ" || call["id"] != bodies[12]["item_id"] ||
		call["id"] == message["id"] || call["call_id"] != "call_test" || call["arguments"] != `{"q":1}` {
		t.Fatalf("invalid final output: %v", items)
	}
	usage := final["usage"].(map[string]any)
	if usage["input_tokens"] != float64(10) || usage["output_tokens"] != float64(5) || usage["total_tokens"] != float64(15) ||
		usage["input_tokens_details"].(map[string]any)["cached_tokens"] != float64(3) ||
		usage["input_tokens_details"].(map[string]any)["cache_write_tokens"] != float64(2) ||
		usage["output_tokens_details"].(map[string]any)["reasoning_tokens"] != float64(2) {
		t.Fatalf("invalid final usage: %v", usage)
	}
}

func TestResponsesStreamWriterIncomplete(t *testing.T) {
	w := newResponsesStreamWriter(StreamMeta{Model: "model_test"})
	var frames [][]byte
	for _, d := range []Delta{
		{Kind: DeltaToolStart, ID: "call_test", Name: "lookup"},
		{Kind: DeltaToolArgs, Args: `{"q":`},
		{Kind: DeltaFinish, Finish: finishLength},
	} {
		frames = append(frames, writeResponsesTestDelta(t, w, d)...)
	}
	tail, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	frames = append(frames, tail...)
	p := newResponsesStreamParser()
	for i, frame := range frames {
		kind, payload, decoded := decodeResponsesTestFrame(t, frame, i)
		got, err := p.Parse(payload)
		if err != nil {
			t.Fatalf("parse event %d: %v", i, err)
		}
		if kind == "response.function_call_arguments.done" {
			t.Fatal("incomplete arguments were marked as done")
		}
		if i == len(frames)-1 {
			snapshot := decoded["response"].(map[string]any)
			if kind != "response.incomplete" || !p.Done() || !reflect.DeepEqual(got, []Delta{{Kind: DeltaFinish, Finish: finishLength}}) ||
				snapshot["incomplete_details"].(map[string]any)["reason"] != "max_output_tokens" || snapshot["usage"] != nil {
				t.Fatalf("unexpected incomplete response: %v, deltas %+v", snapshot, got)
			}
		}
	}
}

func TestResponsesStreamWriterContentFilter(t *testing.T) {
	w := newResponsesStreamWriter(StreamMeta{Model: "model_test"})
	frames := writeResponsesTestDelta(t, w, Delta{Kind: DeltaText, Text: "prefix"})
	writeResponsesTestDelta(t, w, Delta{Kind: DeltaFinish, Finish: finishFilter})
	tail, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	frames = append(frames, tail...)
	p := newResponsesStreamParser()
	var deltas []Delta
	for i, frame := range frames {
		_, payload, _ := decodeResponsesTestFrame(t, frame, i)
		out, err := p.Parse(payload)
		if err != nil {
			t.Fatalf("parse event %d: %v", i, err)
		}
		deltas = append(deltas, out...)
	}
	want := []Delta{{Kind: DeltaText, Text: "prefix"}, {Kind: DeltaFinish, Finish: finishFilter}}
	if !p.Done() || !reflect.DeepEqual(deltas, want) {
		t.Fatalf("filtered response deltas = %+v, want %+v", deltas, want)
	}
}

func TestResponsesStreamWriterRejectsInvalidDeltas(t *testing.T) {
	w := newResponsesStreamWriter(StreamMeta{Model: "model_test"})
	if frames, err := w.Write(Delta{Kind: DeltaToolArgs, Index: 3, Args: "{}"}); err == nil || len(frames) != 0 {
		t.Fatal("accepted arguments before tool start")
	}
	writeResponsesTestDelta(t, w, Delta{Kind: DeltaToolStart, Index: 3, ID: "call_test", Name: "lookup"})
	for _, d := range []Delta{
		{Kind: DeltaToolStart, Index: 3, ID: "call_other", Name: "lookup"},
		{Kind: DeltaToolStart, Index: 4, ID: "call_test", Name: "lookup"},
		{Kind: DeltaFinish, Finish: finishSequence},
	} {
		if frames, err := w.Write(d); err == nil || len(frames) != 0 {
			t.Fatalf("accepted invalid delta: %+v", d)
		}
	}
	writeResponsesTestDelta(t, w, Delta{Kind: DeltaToolArgs, Index: 3, Args: `{"q":`})
	writeResponsesTestDelta(t, w, Delta{Kind: DeltaFinish, Finish: finishTool})
	if frames, err := w.Write(Delta{Kind: DeltaText, Text: "late"}); err == nil || len(frames) != 0 {
		t.Fatal("accepted content after finish")
	}
	if frames, err := w.Close(); !errors.Is(err, ErrUnsupported) || len(frames) != 0 {
		t.Fatalf("completed malformed arguments: %v", err)
	}
}

func TestResponsesStreamReplyLimits(t *testing.T) {
	half := strings.Repeat("x", responsesStreamMaxBytes/2)
	p := newResponsesStreamParser()
	prefix := []string{responseStreamCreate, responseStreamMessageStart, responseStreamPartStart}
	parseResponsesTestEvents(t, p, prefix)
	chunk := strings.Replace(responseStreamText, "你好", half, 1)
	if _, err := p.Parse(responsesTestPayload(3, chunk)); err != nil {
		t.Fatalf("parser rejected first half: %v", err)
	}
	if _, err := p.Parse(responsesTestPayload(4, chunk)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("parser cumulative bytes: %v", err)
	}
	w := newResponsesStreamWriter(StreamMeta{Model: "model_test"})
	writeResponsesTestDelta(t, w, Delta{Kind: DeltaText, Text: half})
	if _, err := w.Write(Delta{Kind: DeltaText, Text: half}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("writer cumulative bytes: %v", err)
	}
	t.Run("writer item count", func(t *testing.T) {
		w := newResponsesStreamWriter(StreamMeta{Model: "model_test"})
		for i := 0; i < responsesStreamMaxSlots; i++ {
			writeResponsesTestDelta(t, w, Delta{Kind: DeltaToolStart, Index: i, ID: fmt.Sprint(i), Name: "func"})
		}
		if _, err := w.Write(Delta{Kind: DeltaToolStart, Index: responsesStreamMaxSlots, ID: "over", Name: "func"}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("writer cumulative count: %v", err)
		}
	})
}
