package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/convert"
	"agentisland.local/core/gateway/ledger"
)

func TestStreamProtocolMatrix(t *testing.T) {
	const chatBody = `{"model":"m","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`
	const responsesBody = `{"model":"m","stream":true,"max_output_tokens":32,"input":"hi"}`
	const geminiTarget = "/v1beta/models/m:streamGenerateContent"
	const geminiUpstreamPath = "/models/m:streamGenerateContent"
	fixtures := []struct {
		protocol                                           gateway.Protocol
		ingress, upstreamPath, requestBody, wire, terminal string
	}{
		{gateway.ProtocolChat, "/v1/chat/completions", "/chat/completions", chatBody, sse(
			`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
			`data: {"choices":[{"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}}`,
			"data: [DONE]",
		), "data: [DONE]"},
		{gateway.ProtocolMessages, "/v1/messages", "/messages", messagesStreamBody, sse(
			`data: {"type":"message_start","message":{"usage":{"input_tokens":8,"output_tokens":0}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}`,
			`data: {"type":"content_block_stop","index":0}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`data: {"type":"message_stop"}`,
		), `"type":"message_stop"`},
		{gateway.ProtocolResponses, "/v1/responses", "/responses", responsesBody, sse(
			`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_a","object":"response","status":"in_progress","output":[]}}`,
			`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg_a","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
			`data: {"type":"response.content_part.added","sequence_number":2,"output_index":0,"content_index":0,"item_id":"msg_a","part":{"type":"output_text","text":"","annotations":[]}}`,
			`data: {"type":"response.output_text.delta","sequence_number":3,"output_index":0,"content_index":0,"item_id":"msg_a","delta":"Hel"}`,
			`data: {"type":"response.output_text.delta","sequence_number":4,"output_index":0,"content_index":0,"item_id":"msg_a","delta":"lo"}`,
			`data: {"type":"response.output_text.done","sequence_number":5,"output_index":0,"content_index":0,"item_id":"msg_a","text":"Hello"}`,
			`data: {"type":"response.content_part.done","sequence_number":6,"output_index":0,"content_index":0,"item_id":"msg_a","part":{"type":"output_text","text":"Hello","annotations":[]}}`,
			`data: {"type":"response.output_item.done","sequence_number":7,"output_index":0,"item":{"id":"msg_a","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello","annotations":[]}]}}`,
			`data: {"type":"response.completed","sequence_number":8,"response":{"id":"resp_a","status":"completed","output":[{"id":"msg_a","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello","annotations":[]}]}],"usage":{"input_tokens":8,"output_tokens":3,"total_tokens":11}}}`,
		), `"type":"response.completed"`},
		{gateway.ProtocolGemini, geminiTarget, geminiUpstreamPath, geminiBody, sse(
			`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`,
			`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]},"finishReason":"STOP"}]}`,
			`data: {"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3,"totalTokenCount":11}}`,
		), `"finishReason":"STOP"`},
	}
	for _, upstream := range fixtures {
		for _, client := range fixtures {
			t.Run(string(upstream.protocol)+"_to_"+string(client.protocol), func(t *testing.T) {
				wire := ": keepalive\r\n\r\n" + strings.ReplaceAll(upstream.wire, "\n", "\r\n")
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != upstream.upstreamPath || r.Header.Get("Accept") != "text/event-stream" {
						t.Errorf("unexpected request path or media type: %s", r.URL.Path)
					}
					if upstream.protocol == gateway.ProtocolGemini {
						if r.URL.Query().Get("alt") != "sse" || r.Header.Get("x-goog-api-key") == "" || r.Header.Get("Authorization") != "" {
							t.Error("Gemini upstream must receive SSE mode and only its documented credential header")
						}
						if strings.Contains(string(ReadAll(r.Body)), `"stream"`) {
							t.Error("Gemini has no stream field in its body")
						}
					}
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					fmt.Fprint(w, wire)
				}))
				defer srv.Close()
				s := newTestServer(t, protocolTestConfig(srv.URL, upstream.protocol))
				w := serveNoRedact(s, protocolReq(client.ingress, client.requestBody))
				if w.Code != http.StatusOK {
					t.Fatalf("status=%d: %s", w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), client.terminal) {
					t.Fatalf("missing terminal event: %s", w.Body.String())
				}
				entries, err := s.ledger.Reconcile()
				if err != nil || len(entries) != 1 || entries[0].Status != ledger.StatusOK {
					t.Fatalf("ledger=%+v err=%v", entries, err)
				}
				if entries[0].Usage["input"] != 8 || entries[0].Usage["output"] != 3 {
					t.Fatalf("ledger usage=%+v", entries[0].Usage)
				}
				if upstream.protocol == client.protocol {
					if w.Body.String() != wire {
						t.Fatalf("same-protocol wire changed: %q", w.Body.String())
					}
					return
				}
				parser, err := convert.NewStreamParser(client.protocol)
				if err != nil {
					t.Fatal(err)
				}
				var text strings.Builder
				var usage convert.Usage
				err = readSSE(bytes.NewReader(w.Body.Bytes()), func(event sseEvent) error {
					deltas, parseErr := parser.Parse(event.data)
					if parseErr != nil {
						return parseErr
					}
					for _, d := range deltas {
						text.WriteString(d.Text)
						usage.Merge(d.Usage)
					}
					return nil
				})
				if err != nil || text.String() != "Hello" || !parser.Done() || usage.InputTokens != 8 || usage.OutputTokens != 3 {
					t.Fatalf("text=%q done=%v usage=%+v err=%v wire=%s", text.String(), parser.Done(), usage, err, w.Body.String())
				}
			})
		}
	}
}

func TestStreamNoGeminiFinishIsInterrupted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sse(`data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`))
	}))
	defer srv.Close()
	for _, path := range []string{"/v1/messages", "/v1beta/models/m:streamGenerateContent"} {
		body := messagesStreamBody
		if strings.Contains(path, "models") {
			body = geminiBody
		}
		s := newTestServer(t, protocolTestConfig(srv.URL, gateway.ProtocolGemini))
		w := serveNoRedact(s, protocolReq(path, body))
		entries, err := s.ledger.Reconcile()
		if err != nil || len(entries) != 1 || entries[0].Status != ledger.StatusInterrupted || strings.Contains(w.Body.String(), "message_stop") {
			t.Fatalf("path=%s ledger=%+v err=%v body=%s", path, entries, err, w.Body.String())
		}
	}
}

func TestStreamNativeResponsesFailureIsNotSuccess(t *testing.T) {
	wire := "event: response.failed\r\ndata: {\"type\":\"response.failed\"}\r\n\r\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, wire)
	}))
	defer srv.Close()
	s := newTestServer(t, protocolTestConfig(srv.URL, gateway.ProtocolResponses))
	w := serveNoRedact(s, protocolReq("/v1/responses", `{"model":"m","input":"hi","stream":true}`))
	entries, err := s.ledger.Reconcile()
	if err != nil || len(entries) != 1 || entries[0].Status != ledger.StatusFailed || w.Body.String() != wire {
		t.Fatalf("ledger=%+v err=%v body=%s", entries, err, w.Body.String())
	}
}
