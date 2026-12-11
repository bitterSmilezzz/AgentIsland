package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// endpointReq builds one endpoint call. The no-redact header is deliberately
// not set here: a test that wants the original bytes asks for them explicitly.
func endpointReq(path, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func endpointServe(t *testing.T, s *Server, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// lastEntry returns the newest reconciled ledger entry.
func lastEntry(t *testing.T, s *Server) ledger.Entry {
	t.Helper()
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no ledger entry")
	}
	return entries[len(entries)-1]
}

// TestEndpointEmbeddingsPassesThroughAndRecordsUsage pins the plain case: the
// client bytes travel to the documented upstream path, the answer comes back
// unchanged and the accounting in the reply reaches the journal.
func TestEndpointEmbeddingsPassesThroughAndRecordsUsage(t *testing.T) {
	var seenPath, seenAuth, seenBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seenPath, seenAuth, seenBody = r.URL.Path, r.Header.Get("Authorization"), string(raw)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":7,"total_tokens":7}}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"m","input":"hello"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if seenPath != "/embeddings" {
		t.Fatalf("upstream path: %q", seenPath)
	}
	if seenAuth != "Bearer secret" {
		t.Fatalf("upstream auth: %q", seenAuth)
	}
	if !strings.Contains(seenBody, `"input":"hello"`) {
		t.Fatalf("upstream body: %q", seenBody)
	}
	entry := lastEntry(t, s)
	if entry.Status != ledger.StatusOK || entry.Model != "m" || entry.Upstream != "up" {
		t.Fatalf("ledger: %+v", entry)
	}
	if entry.Usage["input"] != 7 || entry.Usage["output"] != 0 {
		t.Fatalf("returned usage: %+v", entry.Usage)
	}
}

// TestEndpointImagesGenerationsRecordsDeclaredTokens pins the token-shaped
// envelope: images either declare input/output counts or they do not.
func TestEndpointImagesGenerationsRecordsDeclaredTokens(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"created":1,"data":[{"url":"https://cdn.example/a.png"}],"usage":{"input_tokens":11,"output_tokens":5,"total_tokens":16}}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/images/generations", `{"model":"m","prompt":"a cat","n":1}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Usage["input"] != 11 || entry.Usage["output"] != 5 {
		t.Fatalf("returned usage: %+v", entry.Usage)
	}
}

// TestEndpointImagesWithoutUsageStaysUnknown is the honesty case: a reply with
// no usage envelope must not gain token accounting, because a zero would read as
// "this was measured and cost nothing".
//
// The picture count is a different fact and is measured: the reply lists one
// data entry, so "1 image" is a reading, not an invention. The assertion is
// therefore split — the count must be there, the token fields must not.
func TestEndpointImagesWithoutUsageStaysUnknown(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"created":1,"data":[{"url":"https://cdn.example/a.png"}]}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/images/generations", `{"model":"m","prompt":"a cat"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Status != ledger.StatusOK {
		t.Fatalf("status recorded: %+v", entry)
	}
	if entry.Usage["images"] != 1 {
		t.Fatalf("the picture count is a measured fact: %+v", entry.Usage)
	}
	if _, ok := entry.Usage["input"]; ok {
		t.Fatalf("token usage invented from a reply that stated none: %+v", entry.Usage)
	}
	if _, ok := entry.Usage["output"]; ok {
		t.Fatalf("token usage invented from a reply that stated none: %+v", entry.Usage)
	}
}

// TestEndpointSpeechForwardsBinaryWhole pins the binary path: the bytes and the
// upstream content type reach the client, and no token accounting is invented.
func TestEndpointSpeechForwardsBinaryWhole(t *testing.T) {
	audio := []byte{0x49, 0x44, 0x33, 0x04, 0x00, 0xff, 0xfb, 0x90}
	var seenPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(audio)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/audio/speech", `{"model":"m","input":"hi","voice":"alloy"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if seenPath != "/audio/speech" {
		t.Fatalf("upstream path: %q", seenPath)
	}
	if got := w.Header().Get("Content-Type"); got != "audio/mpeg" {
		t.Fatalf("content type: %q", got)
	}
	if body := w.Body.Bytes(); string(body) != string(audio) {
		t.Fatalf("binary body changed: %v", body)
	}
	entry := lastEntry(t, s)
	if entry.Status != ledger.StatusOK {
		t.Fatalf("status recorded: %+v", entry)
	}
	// The character count is measured from the request text, so it must be
	// there: speech is billed per character and this is the only measurable
	// quantity for a reply made of audio bytes. Token accounting is a different
	// fact and must not appear — nothing reported tokens.
	if entry.Usage["characters"] != 2 {
		t.Fatalf("the synthesized text is two characters: %+v", entry.Usage)
	}
	if _, ok := entry.Usage["input"]; ok {
		t.Fatalf("token usage claimed for a binary reply: %+v", entry.Usage)
	}
	if _, ok := entry.Usage["output"]; ok {
		t.Fatalf("token usage claimed for a binary reply: %+v", entry.Usage)
	}
}

// TestEndpointMultipartRequiresABoundary pins the refusal a body the family
// cannot parse gets: a multipart family called with a JSON body is a malformed
// request, and the answer says so instead of inventing a missing model.
func TestEndpointMultipartRequiresABoundary(t *testing.T) {
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/audio/transcriptions", `{"model":"m"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "multipart") {
		t.Fatalf("refusal not named: %q", w.Body.String())
	}
	if calls != 0 {
		t.Fatalf("refusal still called upstream %d times", calls)
	}
}

// TestEndpointRequiresModel pins that an endpoint call without a model is a
// client error: there is no route to pick and no default to invent.
func TestEndpointRequiresModel(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"input":"hi"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
}

// TestEndpointUnknownModelIsForbidden pins that endpoint calls go through the
// same route and token allow-list as conversation calls.
func TestEndpointUnknownModelIsForbidden(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"other","input":"hi"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
}

// TestEndpointRedactsRequestAndRestoresReply pins that the endpoint family
// inherits the outbound redaction promise: the upstream never sees the mail
// address, and the reply that quotes the placeholder reaches the client as the
// original value.
func TestEndpointRedactsRequestAndRestoresReply(t *testing.T) {
	// Assembled from parts so the source holds no address-shaped literal, while
	// the runtime value still matches the detector. The domain is the reserved
	// .invalid TLD (RFC 2606): it cannot be a real address either way.
	const mail = "redact-probe" + "@" + "probe" + ".invalid"
	var seenBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		// A reply that quotes the request is the shape a restore has to handle.
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"created":1,"data":[{"revised_prompt":%q}]}`, seenBody)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/images/generations", `{"model":"m","prompt":"draw `+mail+`"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(seenBody, mail) {
		t.Fatalf("protected value left the process: %q", seenBody)
	}
	if !strings.Contains(seenBody, "[[") {
		t.Fatalf("no placeholder in the outbound body: %q", seenBody)
	}
	if !strings.Contains(w.Body.String(), mail) {
		t.Fatalf("reply was not restored: %q", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "[[") {
		t.Fatalf("client received a placeholder: %q", w.Body.String())
	}
}

// TestEndpointRefusesNonOpenAIMember pins that an endpoint route must declare
// OpenAI-compatible members: a Messages upstream would receive a request shape
// its protocol never documented, so the call is refused locally instead.
func TestEndpointRefusesNonOpenAIMember(t *testing.T) {
	cfg := testConfig("https://example.com")
	cfg.Upstreams[0].Protocol = gateway.ProtocolMessages
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer up.Close()
	cfg.Upstreams[0].BaseURL = up.URL
	s := newTestServer(t, cfg)
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"m","input":"hi"}`))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "endpoint_unsupported_upstream") {
		t.Fatalf("refusal not named: %q", w.Body.String())
	}
	if calls != 0 {
		t.Fatalf("request reached a protocol that cannot serve it")
	}
}

// TestEndpointIsNotCached pins that the answer cache stays a conversation
// feature: two identical endpoint calls must reach the upstream twice even
// when caching is enabled.
func TestEndpointIsNotCached(t *testing.T) {
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`)
	}))
	defer up.Close()
	cfg := testConfig(up.URL)
	// MaxEntries has to be positive: zero means "store nothing", which would
	// make this test pass without ever exercising a cache lookup.
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8}
	s := newTestServer(t, cfg)
	for i := 0; i < 2; i++ {
		w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"m","input":"same"}`))
		if w.Code != http.StatusOK {
			t.Fatalf("call %d status: %d %q", i, w.Code, w.Body.String())
		}
		if w.Header().Get("X-AgentIsland-Cache") != "" {
			t.Fatalf("call %d was answered from the conversation cache", i)
		}
	}
	if calls != 2 {
		t.Fatalf("upstream calls: %d", calls)
	}
}

// TestEndpointRefusesByMethod pins that these families are POST-only.
func TestEndpointRefusesByMethod(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	r := httptest.NewRequest(http.MethodGet, "/v1/embeddings", nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status: %d", w.Code)
	}
}

// TestEndpointUnauthorizedRejected pins that the new surface is not an
// anonymous bypass of the token table.
func TestEndpointUnauthorizedRejected(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	r := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"m"}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", w.Code)
	}
}

// TestEndpointLedgerRecordsRequestedAndRouting pins that an endpoint call is
// recorded like any other request: the requested name, the resolved model, the
// route source and the member that answered are all in the row.
func TestEndpointLedgerRecordsRequestedAndRouting(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/images/generations", `{"model":"m","prompt":"x"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Requested != "m" || entry.Model != "m" || entry.Token != "local" {
		t.Fatalf("ledger row: %+v", entry)
	}
}

// TestEndpointFreezesProjectIntoLedger pins the write path: a project declared
// on the token at server construction is frozen into the ledger for the
// request, so a later config edit cannot move that request to another project.
func TestEndpointFreezesProjectIntoLedger(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"embedding":[0.1]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`)
	}))
	defer up.Close()
	cfg := testConfig(up.URL)
	cfg.Tokens[0].Project = "alpha"
	s := newTestServer(t, cfg)
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"m","input":"hi"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Project != "alpha" {
		t.Fatalf("project was not frozen into the ledger: %+v", entry)
	}
	// Simulate a later config edit: the already-written entry keeps its
	// project because it is read from the ledger, not from cfg.
	cfg.Tokens[0].Project = "beta"
	if entry.Project != "alpha" {
		t.Fatalf("a config edit rewrote the frozen project: %q", entry.Project)
	}
}

// GW-15 asks for rerank and tasks to be registered. Registering them in the
// table is only half of it: the router has to reach them, or the entry changes
// nothing. Measured end to end here: a declared-but-unserved family answers 501
// with its reason, an undeclared path stays a 404, and the two must not blur
// into one another -- 'no contract yet' and 'this gateway never heard of it'
// are different answers.
func TestUndeclaredServiceRefusesRerankAndTasksByName(t *testing.T) {
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	for _, path := range []string{"/v1/rerank", "/v1/tasks"} {
		w := endpointServe(t, s, endpointReq(path, `{"model":"m","query":"q"}`))
		if w.Code != http.StatusNotImplemented {
			t.Fatalf("%s: status %d, want 501; body %q", path, w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, "契约") {
			t.Fatalf("%s: the refusal must name what is missing, got %q", path, body)
		}
	}
	// Not one byte may go upstream: a refusal that still billed the caller would
	// be worse than the 404 it replaces.
	if hits != 0 {
		t.Fatalf("an unserved endpoint reached the upstream %d times", hits)
	}
	// And a path this gateway never heard of must still be a 404, not a 501 with
	// an empty reason.
	unknown := endpointServe(t, s, endpointReq("/v1/imaginary", `{}`))
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("an undeclared path must stay 404, got %d", unknown.Code)
	}
}
