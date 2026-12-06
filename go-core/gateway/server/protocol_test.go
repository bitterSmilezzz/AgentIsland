package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// protocolTestConfig builds a config whose upstream speaks the given protocol.
func protocolTestConfig(upstreamURL string, protocol gateway.Protocol) config.Config {
	c := testConfig(upstreamURL)
	c.Upstreams[0].Protocol = protocol
	return c
}

func protocolReq(path, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	return r
}

// serveNoRedact keeps body assertions independent from redaction.
func serveNoRedact(s *Server, r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

const (
	chatBody      = `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":32}`
	messagesBody  = `{"model":"m","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`
	responsesBody = `{"model":"m","input":"hi","max_output_tokens":32}`

	messagesReply  = `{"id":"msg_1","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`
	chatReply      = `{"id":"c1","choices":[{"message":{"content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`
	responsesReply = `{"id":"r1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`
)

func TestChatNativeKeepsBytesAndPath(t *testing.T) {
	native := `{"model":"m","stream":false,"custom_field":{"keep":"me"}}`
	var gotBody, gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, gotPath = string(ReadAll(r.Body)), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", native))
	if w.Code != http.StatusOK {
		t.Fatalf("native chat: %d %q", w.Code, w.Body.String())
	}
	if gotBody != native {
		t.Fatalf("same-protocol body changed: %q", gotBody)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("chat upstream path: %q", gotPath)
	}
}

func TestMessagesNativeKeepsBytesAndUsesMessagesAuth(t *testing.T) {
	native := `{"model":"m","max_tokens":8,"custom_field":true,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`
	var gotBody, gotPath, key, version string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, gotPath = string(ReadAll(r.Body)), r.URL.Path
		key, version = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, messagesReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/messages", native))
	if w.Code != http.StatusOK || w.Body.String() != messagesReply {
		t.Fatalf("native messages: %d %q", w.Code, w.Body.String())
	}
	if gotBody != native {
		t.Fatalf("same-protocol body changed: %q", gotBody)
	}
	if gotPath != "/messages" {
		t.Fatalf("messages upstream path: %q", gotPath)
	}
	if key != "secret" || version != "2023-06-01" {
		t.Fatalf("messages auth: x-api-key=%q anthropic-version=%q", key, version)
	}
}

// A Responses upstream needs no adapter when the client speaks Responses
// too: request and reply pass through untouched.
func TestResponsesNativeKeepsBytesAndPath(t *testing.T) {
	native := `{"model":"m","input":"hi","custom_field":{"keep":"me"}}`
	var gotBody, gotPath, auth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, gotPath, auth = string(ReadAll(r.Body)), r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, responsesReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolResponses))
	w := serveNoRedact(s, protocolReq("/v1/responses", native))
	if w.Code != http.StatusOK {
		t.Fatalf("native responses: %d %q", w.Code, w.Body.String())
	}
	if gotBody != native || gotPath != "/responses" {
		t.Fatalf("responses passthrough: path=%q body=%q", gotPath, gotBody)
	}
	if auth != "Bearer secret" {
		t.Fatalf("responses upstream must use bearer: %q", auth)
	}
}

func TestChatIngressToMessagesUpstream(t *testing.T) {
	var gotPath, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotBody = r.URL.Path, string(ReadAll(r.Body))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, messagesReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"choices"`) {
		t.Fatalf("chat ingress to messages upstream: %d %q", w.Code, w.Body.String())
	}
	if gotPath != "/messages" {
		t.Fatalf("upstream path: %q", gotPath)
	}
	if !strings.Contains(gotBody, "max_tokens") || strings.Contains(gotBody, "max_output_tokens") {
		t.Fatalf("request must be Messages shaped: %s", gotBody)
	}
}

func TestMessagesIngressToChatUpstream(t *testing.T) {
	var gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/messages", messagesBody))
	if w.Code != http.StatusOK {
		t.Fatalf("messages ingress to chat upstream: %d %q", w.Code, w.Body.String())
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("upstream path: %q", gotPath)
	}
	var v map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v["type"] != "message" {
		t.Fatalf("reply must be Messages shaped: %v %v", v, err)
	}
}

// TestResponsesCrossProtocolDirections covers both Responses directions. The
// stub answers in the protocol its path names, so a wrong conversion shows up
// as an unconvertible reply rather than a matching one.
func TestResponsesCrossProtocolDirections(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			fmt.Fprint(w, chatReply)
		case strings.HasSuffix(r.URL.Path, "/responses"):
			fmt.Fprint(w, responsesReply)
		default:
			fmt.Fprint(w, messagesReply)
		}
	}))
	defer up.Close()
	t.Run("responses ingress to chat upstream", func(t *testing.T) {
		s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
		w := serveNoRedact(s, protocolReq("/v1/responses", responsesBody))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "output_text") {
			t.Fatalf("responses->chat: %d %q", w.Code, w.Body.String())
		}
	})
	t.Run("chat ingress to responses upstream", func(t *testing.T) {
		s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolResponses))
		w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"choices"`) {
			t.Fatalf("chat->responses: %d %q", w.Code, w.Body.String())
		}
	})
}

func TestUnconvertibleRequestFailsBeforeUpstream(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	// thinking is Messages-only; the Chat target must refuse it.
	body := `{"model":"m","max_tokens":16,"thinking":{"type":"enabled"},"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`
	w := serveNoRedact(s, protocolReq("/v1/messages", body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unconvertible request must be 400: %d %q", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("upstream was contacted for an unconvertible request")
	}
}

func TestChatNativeStreamStillPassesThrough(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", `{"model":"m","stream":true,"messages":[]}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data: [DONE]") {
		t.Fatalf("native chat SSE: %d %q", w.Code, w.Body.String())
	}
}

func TestMalformedUpstreamReplyIs502(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not-json")
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unconvertible upstream reply must be 502: %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "not-json") {
		t.Fatal("raw upstream body leaked through the error")
	}
	if ct := w.Header().Get("Content-Type"); ct == "application/json" {
		t.Fatal("JSON header was written before conversion succeeded")
	}
}

func TestUnexpectedSSEIs502(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {}\n\n")
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unexpected SSE must be 502: %d %q", w.Code, w.Body.String())
	}
}

func TestCrossProtocolRedactionRunsAfterConversion(t *testing.T) {
	phone := "138" + "0013" + "8000"
	var captured []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, messagesReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	body := `{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"联系` + phone + `"}]}`
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, protocolReq("/v1/chat/completions", body))
	if w.Code != http.StatusOK {
		t.Fatalf("redacted cross-protocol: %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(string(captured), phone) {
		t.Fatal("converted request was not redacted")
	}
	if !json.Valid(captured) {
		t.Fatalf("redacted converted body must stay JSON: %s", captured)
	}
}

func TestOutboundAuthIsolatedFromClientCredential(t *testing.T) {
	var auth, key, version string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, key, version = r.Header.Get("Authorization"), r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		fmt.Fprint(w, messagesReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolMessages))
	serveNoRedact(s, protocolReq("/v1/messages", messagesBody))
	if strings.Contains(auth, testToken) || key == testToken {
		t.Fatal("client token leaked to the upstream")
	}
	if key != "secret" || version != "2023-06-01" {
		t.Fatalf("messages outbound auth: x-api-key=%q anthropic-version=%q", key, version)
	}
}

func TestUpstreamCredentialResolvedPerRequest(t *testing.T) {
	resolved := 0
	cfg := protocolTestConfig("https://example.invalid", gateway.ProtocolChat)
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	cfg.Upstreams[0].BaseURL = up.URL
	l, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, l, func(string) (string, error) {
		resolved++
		return "secret", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	if resolved != calls+1 { // one resolution at New, then one per request
		t.Fatalf("resolved=%d calls=%d", resolved, calls)
	}
}

func TestUpstreamRedirectNotFollowed(t *testing.T) {
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected = true
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	s := newTestServer(t, protocolTestConfig(origin.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
	if redirected {
		t.Fatal("credential-bearing request followed a redirect")
	}
	if w.Code != http.StatusTemporaryRedirect && w.Code != http.StatusBadGateway {
		t.Fatalf("redirect must not be replayed: %d", w.Code)
	}
}

func TestNewRoutesRecordIntentAndResult(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		protocol   gateway.Protocol
		reply      string
	}{
		{"/v1/messages", messagesBody, gateway.ProtocolMessages, messagesReply},
		{"/v1/responses", `{"model":"m","input":"hi"}`, gateway.ProtocolResponses, responsesReply},
		{"/v1/chat/completions", chatBody, gateway.ProtocolMessages, messagesReply},
	} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, tc.reply)
		}))
		s := newTestServer(t, protocolTestConfig(up.URL, tc.protocol))
		w := serveNoRedact(s, protocolReq(tc.path, tc.body))
		up.Close()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %q", tc.path, w.Code, w.Body.String())
		}
		entries, err := s.ledger.Reconcile()
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Status != ledger.StatusOK {
			t.Fatalf("%s ledger: %+v", tc.path, entries)
		}
	}
}

// ctxTransport records whether the outbound request carried a cancelable
// context and blocks until it is canceled, like a slow upstream would.
type ctxTransport struct{ canceled chan struct{} }

func (c *ctxTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer close(c.canceled)
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestRequestCancellationPropagatesUpstream(t *testing.T) {
	// The ledger directory is deliberately NOT t.TempDir().
	//
	// t.TempDir registers a RemoveAll that the testing package runs during its own
	// cleanup pass, and the handler goroutine below writes the request ledger from
	// another goroutine. In CI that surfaced as "TempDir RemoveAll cleanup:
	// directory not empty", which reads as a product failure while it is really
	// teardown ordering. Keeping the directory out of t.TempDir's list does NOT
	// remove every ordering question — t.Cleanup still runs after this function
	// returns — but it does stop the testing package from deleting a directory
	// this test is still responsible for, and it keeps that deletion next to the
	// wait that makes it safe. That is a structural change, not a proven fix: the
	// flake has never reproduced on this machine at any count, so no local run can
	// show the old shape failing.
	dir, err := os.MkdirTemp("", "gateway-cancel-ledger-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := ledger.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	transport := &ctxTransport{canceled: make(chan struct{})}
	s, err := New(testConfig("https://example.invalid"), l, func(string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	s.client.Transport = transport
	ctx, cancel := context.WithCancel(context.Background())
	r := protocolReq("/v1/chat/completions", chatBody).WithContext(ctx)
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		s.Handler().ServeHTTP(httptest.NewRecorder(), r)
	}()
	select {
	case <-transport.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("outbound request context was not canceled")
	}
	// Wait for the handler before returning: it writes the request ledger, and
	// t.TempDir cleanup runs RemoveAll as soon as the test ends. Returning while the
	// goroutine still holds the directory made this test flaky with
	// "TempDir RemoveAll cleanup: directory not empty".
	select {
	case <-handled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after the outbound context was canceled")
	}
}
