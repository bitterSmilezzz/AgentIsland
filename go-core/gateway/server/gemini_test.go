package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// This file is the Gemini half of the HTTP gate. Gemini is the only protocol
// that names the model and the streaming mode in the URL, so the ingress has to
// read them from the path and the upstream URL has to be built from them.

const (
	geminiBody  = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":32}}`
	geminiReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}`
)

// TestGeminiIngressToChatUpstream proves the path model reaches the emitted
// body: the body has no model field, so a conversion that forgot the path fact
// would send an empty model upstream.
func TestGeminiIngressToChatUpstream(t *testing.T) {
	var gotPath, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotBody = r.URL.Path, string(ReadAll(r.Body))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1beta/models/m:generateContent", geminiBody))
	if w.Code != http.StatusOK {
		t.Fatalf("gemini ingress to chat upstream: %d %q", w.Code, w.Body.String())
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("upstream path: %q", gotPath)
	}
	if !strings.Contains(gotBody, `"model":"m"`) {
		t.Fatalf("the path model must be written into the chat body: %s", gotBody)
	}
	if !strings.Contains(w.Body.String(), `"candidates"`) {
		t.Fatalf("the reply must be Gemini shaped: %s", w.Body.String())
	}
}

// TestChatIngressToGeminiUpstream covers the other direction, where the model
// and the method have to be put into the upstream URL.
func TestChatIngressToGeminiUpstream(t *testing.T) {
	var gotPath, gotQuery string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, geminiReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolGemini))
	w := serveNoRedact(s, protocolReq("/v1/chat/completions", chatBody))
	if w.Code != http.StatusOK {
		t.Fatalf("chat ingress to gemini upstream: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"choices"`) {
		t.Fatalf("the reply must be Chat shaped: %s", w.Body.String())
	}
	if gotPath != "/models/m:generateContent" {
		t.Fatalf("gemini upstream path: %q", gotPath)
	}
	if gotQuery != "" {
		t.Fatalf("a non-streaming call must not ask for SSE: %q", gotQuery)
	}
}

// TestUpstreamPath pins the URL shapes, including the streaming method and the
// SSE query Gemini needs to answer with events instead of a JSON array.
func TestUpstreamPath(t *testing.T) {
	cases := []struct {
		name     string
		protocol gateway.Protocol
		base     string
		model    string
		stream   bool
		want     string
		ok       bool
	}{
		{"chat appended", gateway.ProtocolChat, "https://a/v1", "", false, "https://a/v1/chat/completions", true},
		{"chat pinned", gateway.ProtocolChat, "https://a/v1/chat/completions", "", false, "https://a/v1/chat/completions", true},
		{"messages", gateway.ProtocolMessages, "https://a/v1/", "", false, "https://a/v1/messages", true},
		{"responses", gateway.ProtocolResponses, "https://a/v1", "", false, "https://a/v1/responses", true},
		{"gemini", gateway.ProtocolGemini, "https://a/v1beta", "m", false, "https://a/v1beta/models/m:generateContent", true},
		{"gemini stream", gateway.ProtocolGemini, "https://a/v1beta", "m", true, "https://a/v1beta/models/m:streamGenerateContent?alt=sse", true},
		{"gemini pinned", gateway.ProtocolGemini, "https://a/v1beta/models/m:generateContent", "m", false, "https://a/v1beta/models/m:generateContent", true},
		{"gemini without model", gateway.ProtocolGemini, "https://a/v1beta", "", false, "", false},
		{"unknown", gateway.Protocol("bogus"), "https://a", "", false, "", false},
	}
	for _, c := range cases {
		got, ok := upstreamPath(c.protocol, c.base, c.model, c.stream)
		if ok != c.ok || got != c.want {
			t.Fatalf("%s: got %q/%t want %q/%t", c.name, got, ok, c.want, c.ok)
		}
	}
}

// TestGeminiIngressRejectsUnknownPath keeps the ingress narrow: only the two
// documented methods are a Gemini request.
func TestGeminiIngressRejectsUnknownPath(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	for _, path := range []string{
		"/v1beta/models/m:countTokens",
		"/v1beta/models/:generateContent",
		"/v1beta/models/m",
		"/v1beta/models/a/b:generateContent",
		"/v1beta/other",
	} {
		w := serveNoRedact(s, protocolReq(path, geminiBody))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s must not be a Gemini request: %d %q", path, w.Code, w.Body.String())
		}
	}
	if called {
		t.Fatal("upstream was contacted for an unknown Gemini path")
	}
}

// TestGeminiIngressAcceptsGoogAPIKey covers the header Gemini SDKs send. The
// ?key= query form is refused on purpose: a credential in a URL is logged.
func TestGeminiIngressAcceptsGoogAPIKey(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	withHeader := func(value string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1beta/models/m:generateContent", strings.NewReader(geminiBody))
		r.Header.Set("Content-Type", "application/json")
		if value != "" {
			r.Header.Set("x-goog-api-key", value)
		}
		return r
	}
	if w := serveNoRedact(s, withHeader(testToken)); w.Code != http.StatusOK {
		t.Fatalf("x-goog-api-key must authenticate: %d %q", w.Code, w.Body.String())
	}
	if w := serveNoRedact(s, withHeader("wrong")); w.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong key must be refused: %d", w.Code)
	}
	query := httptest.NewRequest(http.MethodPost, "/v1beta/models/m:generateContent?key=wrong", strings.NewReader(geminiBody))
	if w := serveNoRedact(s, query); w.Code != http.StatusUnauthorized {
		t.Fatalf("a key in the query must not authenticate: %d", w.Code)
	}
}

// TestGeminiModelDisagreementIsRejected pins the conflict rule: a body model
// that contradicts the path model is a client bug, not a value to pick.
func TestGeminiModelDisagreementIsRejected(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	body := `{"model":"other","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	w := serveNoRedact(s, protocolReq("/v1beta/models/m:generateContent", body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a model disagreement must be 400: %d %q", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("upstream was contacted for a disagreeing request")
	}
}

// TestGeminiStreamingRefusedBeforeUpstream keeps the streaming gate honest for
// the new ingress: the stream mode comes from the method name, and it is still
// refused until event translation exists.
func TestGeminiStreamingRefusedBeforeUpstream(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	w := serveNoRedact(s, protocolReq("/v1beta/models/m:streamGenerateContent", geminiBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("streaming must be 400: %d %q", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("upstream was contacted for a refused stream")
	}
}

// TestGeminiUnconvertibleRequestFailsBeforeUpstream covers a Gemini input the
// neutral form cannot carry, refused before any credential is used.
func TestGeminiUnconvertibleRequestFailsBeforeUpstream(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))
	body := `{"contents":[{"role":"user","parts":[{"fileData":{"fileUri":"gs://b/o"}}]}]}`
	w := serveNoRedact(s, protocolReq("/v1beta/models/m:generateContent", body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("an unconvertible request must be 400: %d %q", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("upstream was contacted for an unconvertible request")
	}
}
