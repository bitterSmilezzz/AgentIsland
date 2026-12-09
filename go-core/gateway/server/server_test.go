package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/redact"
)

const testToken = "tok_test_123"

func testConfig(upstreamURL string) config.Config {
	c := config.Default()
	sum := sha256.Sum256([]byte(testToken))
	c.Tokens = []config.Token{{ID: "local", Hash: "sha256:" + hex.EncodeToString(sum[:]), AllowModels: []string{"m"}}}
	c.Upstreams = []config.Upstream{{Name: "up", BaseURL: upstreamURL, AuthRef: "ENV:TEST", Models: []string{"m"}}}
	c.Routes = []config.Route{{Model: "m", Strategy: gateway.StrategySmart, Members: []string{"up"}}}
	return c
}

func newTestServer(t *testing.T, cfg config.Config) *Server {
	return newTestServerIn(t, cfg, t.TempDir())
}

// newTestServerIn keeps the ledger directory: a test that has to say something
// about what was recorded after the server stopped cannot recover the path from
// a Server, and guessing it would defeat the point.
func newTestServerIn(t *testing.T, cfg config.Config, ledgerDir string) *Server {
	t.Helper()
	l, err := ledger.New(ledgerDir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, l, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func req(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestUnauthorizedRejected(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized: %d", w.Code)
	}
}

func TestOrdinaryIngressRejectsBodiesBeforeForwarding(t *testing.T) {
	valid := "{\"model\":\"m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}"
	for _, tc := range []struct {
		name, body string
		wantStatus int
	}{
		{"malformed", valid[:len(valid)-1], http.StatusBadRequest},
		// Three guards answer a bad body with the same 400: the decoder refuses it,
		// an empty model name is refused, and a name that resolves to no route is
		// refused (the last one answers 403, so it is only "refused" and not 400).
		// That is why this table cannot prove *which* guard fired: dropping the
		// decoder error alone still returns 400 through the empty name, and dropping
		// both leaves the deep-nesting case answered by the route lookup instead.
		// Measured 2026-12-10: with both guards weakened the deep case answers 403,
		// so the boundary here is "never forwarded", not "a particular guard fired".
		// The status is the contract; the guard that produced it is not.		{"wrong field type", `{"model":123}`, http.StatusBadRequest},
		// A body nested past the decoder's own limit. Which guard refuses it cannot be
		// pinned (the 400 above comes from three places), but "the upstream was never
		// called" is the part that matters and the part every guard must preserve.
		{"too deeply nested", strings.Repeat("[", 20_000) + strings.Repeat("]", 20_000), http.StatusBadRequest},
		{"exact limit", valid + strings.Repeat(" ", MaxBody-len(valid)), http.StatusOK},
		{"over limit", valid + strings.Repeat(" ", MaxBody-len(valid)+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, testConfig("https://example.invalid"))
			calls := 0
			s.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{\"choices\":[]}"))}, nil
			})
			w := serveNoRedact(s, req(tc.body))
			if w.Code != tc.wantStatus {
				t.Fatalf("ingress body boundary: got HTTP %d, want %d", w.Code, tc.wantStatus)
			}
			expectedCalls := 0
			if tc.wantStatus == http.StatusOK {
				expectedCalls = 1
			}
			if entries := reconcile(t, s); calls != expectedCalls || len(entries) != expectedCalls {
				t.Fatalf("upstream calls = %d, ledger entries = %d, want %d of each", calls, len(entries), expectedCalls)
			}
		})
	}
}

func TestNonStreamingSuccess(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[]}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"choices"`) {
		t.Fatalf("bad response: %d %q", w.Code, w.Body.String())
	}
}

func TestStreamingPassThroughAndDone(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data: [DONE]") {
		t.Fatalf("stream: %d %q", w.Code, w.Body.String())
	}
}

func TestUpstreamErrorStatus(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","messages":[]}`))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("429 must propagate: %d", w.Code)
	}
}

func TestMalformedUpstreamJSON(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not-json")
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","messages":[]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("upstream bytes pass through: %d", w.Code)
	}
}

func TestJSONRedactionOnlyStrings(t *testing.T) {
	phone := "138" + "0013" + "8000"
	var captured []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = ReadAll(r.Body)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	body := `{"model":"m","messages":[{"role":"user","content":"联系` + phone + `"}],"n":` + phone + `}`
	s.Handler().ServeHTTP(w, req(body))
	var v map[string]any
	if err := json.Unmarshal(captured, &v); err != nil {
		t.Fatalf("redacted body must remain valid JSON: %v", err)
	}
	msgs := v["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].(string)
	if strings.Contains(content, phone) {
		t.Fatal("string was not redacted")
	}
	if !strings.Contains(string(captured), phone) {
		t.Fatal("number field must stay untouched")
	}
}

func TestJSONRedactionRejectsInvalidBody(t *testing.T) {
	r := redact.New(redact.Config{})
	if _, _, err := RedactJSON([]byte("{"), r); err == nil {
		t.Fatal("invalid JSON must be rejected")
	}
}

func TestLedgerHasIntentAndResult(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) }))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","messages":[]}`))
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != ledger.StatusOK {
		t.Fatalf("ledger: %+v", entries)
	}
}

func ReadAll(r io.Reader) []byte { b, _ := io.ReadAll(r); return b }

func TestNewRejectsMissingLedgerOrResolver(t *testing.T) {
	cfg := testConfig("https://example.com")
	if _, err := New(cfg, nil, func(string) (string, error) { return "k", nil }); err == nil {
		t.Fatal("a nil ledger must be rejected at construction")
	}
	l, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, l, nil); err == nil {
		t.Fatal("a nil credential resolver must be rejected at construction")
	}
}
