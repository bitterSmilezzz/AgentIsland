package convert

import (
	"encoding/json"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

func TestStreamParallelToolArguments(t *testing.T) {
	for _, target := range []gateway.Protocol{gateway.ProtocolMessages, gateway.ProtocolResponses, gateway.ProtocolGemini} {
		t.Run(string(target), func(t *testing.T) {
			writer, err := NewStreamWriter(target, StreamMeta{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			input := []Delta{
				{Kind: DeltaText, Text: "working"},
				{Kind: DeltaToolStart, Index: 0, ID: "call_a", Name: "lookup"},
				{Kind: DeltaToolArgs, Index: 0, Args: `{"id":`},
				{Kind: DeltaToolStart, Index: 1, ID: "call_b", Name: "lookup"},
				{Kind: DeltaToolArgs, Index: 1, Args: `{"id":`},
				{Kind: DeltaToolArgs, Index: 0, Args: `1}`},
				{Kind: DeltaToolArgs, Index: 1, Args: `2}`},
				{Kind: DeltaFinish, Finish: finishTool},
			}
			var frames [][]byte
			for i, d := range input {
				out, err := writer.Write(d)
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 && len(out) == 0 {
					t.Fatal("the initial text was buffered")
				}
				frames = append(frames, out...)
			}
			tail, err := writer.Close()
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, tail...)
			parser, err := NewStreamParser(target)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			var text, finish string
			args := map[int]string{}
			for _, frame := range frames {
				for _, line := range strings.Split(string(frame), "\n") {
					if data, ok := strings.CutPrefix(line, "data: "); ok {
						deltas, err := parser.Parse([]byte(data))
						if err != nil {
							t.Fatalf("frame %s: %v", data, err)
						}
						for _, d := range deltas {
							text += d.Text
							if d.Kind == DeltaToolStart {
								ids = append(ids, d.ID)
							}
							if d.Kind == DeltaToolArgs {
								args[d.Index] += d.Args
							}
							if d.Kind == DeltaFinish {
								finish = d.Finish
							}
						}
					}
				}
			}
			if text != "working" || finish != finishTool || !parser.Done() || strings.Join(ids, ",") != "call_a,call_b" || args[0] != `{"id":1}` || args[1] != `{"id":2}` {
				t.Fatalf("text=%q finish=%q ids=%v args=%v", text, finish, ids, args)
			}
		})
	}
}

func TestStreamGeminiRejectsUnrepresentableChunks(t *testing.T) {
	for _, payload := range []string{
		`{"candidates":[{"content":{"parts":[{"text":"hidden","thought":true}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"f","args":{},"willContinue":true}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"x","thoughtSignature":"abc"}]}}]}`,
		`{"candidates":[{},{}]}`,
		`{"promptFeedback":{"blockReason":"SAFETY"}}`,
		`{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`,
		`{"usageMetadata":{"promptTokenCount":1,"totalTokenCount":9}}`,
	} {
		p := &geminiStreamParser{}
		if _, err := p.Parse([]byte(payload)); err == nil || p.Done() {
			t.Fatalf("unexpected success for %s", payload)
		}
	}
}

func TestStreamGeminiFunctionCallIDsRoundTripThroughHistory(t *testing.T) {
	body := `{"contents":[{"role":"user","parts":[{"text":"look up both"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"lookup","args":{"id":1}}},{"functionCall":{"id":"b","name":"lookup"}}]},{"role":"user","parts":[{"functionResponse":{"id":"b","name":"lookup","response":{"result":"second"}}},{"functionResponse":{"id":"a","name":"lookup","response":{"result":"first"}}}]}]}`
	req, err := ParseRequest(gateway.ProtocolGemini, Facts{Model: "m", Stream: true}, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if req.Messages[2].ToolCallID != "b" || req.Messages[3].ToolCallID != "a" {
		t.Fatalf("responses bound to wrong IDs: %+v", req.Messages)
	}
	if args := req.Messages[1].ToolCalls[1].Args; string(args) != "{}" || !json.Valid(args) {
		t.Fatalf("empty arguments = %s", args)
	}
}
