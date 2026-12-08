package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// This file is the HTTP half of the streaming gate. A translated stream has to
// keep the client's frame vocabulary and its terminator, and an upstream that
// stops early must not look like a finished answer.

const messagesStreamBody = `{"model":"m","max_tokens":16,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`

// sse joins frames the way a server writes them.
func sse(frames ...string) string {
	return strings.Join(frames, "\n\n") + "\n\n"
}

// TestStreamChatUpstreamToMessagesClient is the pair that matters most: a
// Messages client (Claude Code) behind a Chat upstream.
func TestStreamChatUpstreamToMessagesClient(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sse(
			`data: {"choices":[{"delta":{"role":"assistant","content":"Hi"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
			`data: [DONE]`,
		)))
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/messages", messagesStreamBody))
	if w.Code != http.StatusOK {
		t.Fatalf("stream: %d %q", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"event: message_start", "text_delta", `"text":"Hi"`, "event: message_delta", "event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in:\n%s", want, body)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(body), `{"type":"message_stop"}`) {
		t.Fatalf("the stream must end with message_stop: %s", body)
	}
	if !strings.Contains(body, `"output_tokens":5`) {
		t.Fatalf("the usage must reach the client: %s", body)
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != ledger.StatusOK {
		t.Fatalf("ledger: %+v", entries)
	}
	if entries[0].Usage["input"] != 10 || entries[0].Usage["output"] != 5 {
		t.Fatalf("stream usage must be recorded: %+v", entries[0].Usage)
	}
}

// TestStreamMessagesUpstreamToChatClient covers the other direction, including
// the terminator a Chat client waits for.
func TestStreamMessagesUpstreamToChatClient(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sse(
			`event: message_start`+"\n"+`data: {"type":"message_start","message":{"usage":{"input_tokens":7,"output_tokens":1}}}`,
			`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`,
			`event: content_block_stop`+"\n"+`data: {"type":"content_block_stop","index":0}`,
			`event: message_delta`+"\n"+`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
		)))
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", `{"model":"m","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("stream: %d %q", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"content":"Hi"`) || !strings.Contains(body, `"finish_reason":"stop"`) {
		t.Fatalf("bad chat stream: %s", body)
	}
	if !strings.Contains(body, `"prompt_tokens":7`) {
		t.Fatalf("the input count must survive the split usage: %s", body)
	}
	if !strings.HasSuffix(strings.TrimSpace(body), "data: [DONE]") {
		t.Fatalf("the stream must end with [DONE]: %s", body)
	}
}

// TestStreamMessagesNativePassthrough keeps same-protocol streams byte-exact,
// and uses the Messages terminator rather than Chat's [DONE].
func TestStreamMessagesNativePassthrough(t *testing.T) {
	native := sse(
		`event: message_start`+"\n"+`data: {"type":"message_start","message":{"usage":{"input_tokens":7,"output_tokens":0,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}`,
		`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"native extension"}}`,
		`event: message_delta`+"\n"+`data: {"type":"message_delta","usage":{"output_tokens":4}}`,
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
	)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(native))
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/messages", messagesStreamBody))
	if w.Code != http.StatusOK {
		t.Fatalf("native stream: %d %q", w.Code, w.Body.String())
	}
	if w.Body.String() != native {
		t.Fatalf("same-protocol stream changed:\n got %q\nwant %q", w.Body.String(), native)
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != ledger.StatusOK {
		t.Fatalf("a terminated stream must be recorded as ok: %+v", entries)
	}
	usage := entries[0].Usage
	if usage["input"] != 12 || usage["output"] != 4 || usage["cached_input"] != 2 || usage["cache_write_input"] != 3 {
		t.Fatalf("native stream ledger usage: %+v", usage)
	}
}

func TestStreamAcceptsOneByteUpstreamReads(t *testing.T) {
	const native = "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"}}]}\r\n\r\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\r\n\r\n" +
		"data: {\"choices\":[],\r\ndata: \"usage\":{\"prompt_tokens\":8,\"completion_tokens\":3}}\r\n\r\n" +
		"data: [DONE]\r\n\r\n"
	for _, tc := range []struct {
		name, path, request string
	}{
		{"native", "/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`},
		{"translated", "/v1/messages", messagesStreamBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, protocolTestConfig("https://example.invalid", gateway.ProtocolChat))
			s.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
					Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(native)))}, nil
			})
			w := serveNoRedact(s, protocolReq(tc.path, tc.request))
			if w.Code != http.StatusOK {
				t.Fatalf("single-byte reads: status %d %q", w.Code, w.Body.String())
			}
			body := w.Body.String()
			if tc.name == "native" && body != native {
				t.Fatalf("native stream bytes changed across CRLF and UTF-8 boundaries: %q", body)
			}
			if tc.name == "translated" && (!strings.Contains(body, `"text":"你好"`) || !strings.Contains(body, "event: message_stop")) {
				t.Fatalf("translated stream lost text or its terminator across byte boundaries: %q", body)
			}
			entries := reconcile(t, s)
			if len(entries) != 1 || entries[0].Status != ledger.StatusOK || entries[0].Usage["input"] != 8 || entries[0].Usage["output"] != 3 {
				t.Fatalf("single-byte stream lost its completion or multiline usage: %+v", entries)
			}
		})
	}
}

// TestStreamWithoutTerminatorIsInterrupted requires an honest ending when the upstream stops early.
func TestStreamWithoutTerminatorIsInterrupted(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sse(`data: {"choices":[{"delta":{"content":"半句"}}]}`)))
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/messages", messagesStreamBody))
	if w.Code != http.StatusOK {
		t.Fatalf("headers are already sent: %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "message_stop") {
		t.Fatalf("a truncated stream must not claim completion: %s", w.Body.String())
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != ledger.StatusInterrupted {
		t.Fatalf("ledger: %+v", entries)
	}
}

// TestStreamUnconvertibleFrameEndsWithError covers a frame the neutral form
// cannot carry: the client gets an error event, not a silent gap.
func TestStreamUnconvertibleFrameEndsWithError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sse(
			`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"想"}}`,
			`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
		)))
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", `{"model":"m","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	body := w.Body.String()
	if !strings.Contains(body, "could not be converted") {
		t.Fatalf("the client must be told: %s", body)
	}
	if strings.Contains(body, "data: [DONE]") {
		t.Fatalf("a failed stream must not end with [DONE]: %s", body)
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != ledger.StatusFailed {
		t.Fatalf("ledger: %+v", entries)
	}
}
