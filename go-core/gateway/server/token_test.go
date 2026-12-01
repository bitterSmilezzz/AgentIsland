package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// tokenConfig builds a config whose single token carries the given limits.
func tokenConfig(upstreamURL string, token config.Token) config.Config {
	c := testConfig(upstreamURL)
	sum := sha256.Sum256([]byte(testToken))
	token.Hash = "sha256:" + hex.EncodeToString(sum[:])
	if len(token.ID) == 0 {
		token.ID = "local"
	}
	c.Tokens = []config.Token{token}
	return c
}

// askFrom posts the standard body from a given address.
func askFrom(t *testing.T, s *Server, addr string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatAsk))
	r.RemoteAddr = addr
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// TestTokenBudgetIgnoresCacheAvoidedUsage pins where the saving stops being a
// saving: a hit records the usage it avoided so the saving stays computable, but
// it must not spend the budget.
//
// The stub reports 4 input + 2 output tokens. With a budget of 10 the first
// request spends 6. Requests two and three are served from cache: if their
// avoided 6 tokens each were counted, the recorded spend would be 12 and 18, and
// the caller would be refused for having used the cache.
func TestTokenBudgetIgnoresCacheAvoidedUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	}))
	defer up.Close()
	cfg := tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, Budget: 10})
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)

	for i := 1; i <= 3; i++ {
		if w := askFrom(t, s, "127.0.0.1:1"); w.Code != http.StatusOK {
			t.Fatalf("request %d must be served: %d %q", i, w.Code, w.Body.String())
		}
	}
	entries := reconcile(t, s)
	// Two records, not three: a cache hit's id is derived from the answer's key
	// and the config revision, so repeat hits collapse into one record under the
	// journal's "never add twice" rule. The compression is deliberate — it is
	// what keeps the avoided usage from being summed once per hit — and it means
	// the journal cannot report how many callers a cached answer served.
	if len(entries) != 2 {
		t.Fatalf("one miss and one compressed hit: %+v", entries)
	}
	if entries[0].Upstream != "up" {
		t.Fatalf("the first request is the one that reached upstream: %+v", entries[0])
	}
	// The avoided figure is really in the journal — otherwise this test would
	// pass for the wrong reason.
	for _, entry := range entries[1:] {
		if !gateway.IsCacheHit(entry.Upstream) {
			t.Fatalf("later requests must be cache hits: %+v", entry)
		}
		if entry.Usage["input"] != 4 || entry.Usage["output"] != 2 {
			t.Fatalf("the hit records what it avoided: %+v", entry.Usage)
		}
	}
}

// TestTokenExpiryIsRefused pins the expiry limit at the ingress: an expired
// token is a 403 that names the reason, and no upstream is contacted.
func TestTokenExpiryIsRefused(t *testing.T) {
	up, seen := upstreamRecorder(t)
	past := time.Now().Add(-time.Hour).Format(time.RFC3339)
	s := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, ExpiresAt: past}))
	w := askFrom(t, s, "127.0.0.1:1234")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), gateway.TokenExpired) {
		t.Fatalf("expired token: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("an expired token must not reach the upstream: %d", len(*seen))
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused request writes no ledger entry: %+v", entries)
	}
}

// TestTokenFutureExpiryPasses keeps the boundary honest: a token that has not
// expired yet still works.
func TestTokenFutureExpiryPasses(t *testing.T) {
	up, _ := upstreamRecorder(t)
	future := time.Now().Add(time.Hour).Format(time.RFC3339)
	s := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, ExpiresAt: future}))
	if w := askFrom(t, s, "127.0.0.1:1234"); w.Code != http.StatusOK {
		t.Fatalf("unexpired token: %d %q", w.Code, w.Body.String())
	}
}

// TestTokenModelScopeIsRefused pins the model limit at the ingress, separate
// from routing: the token's allow-list is checked against the resolved model.
func TestTokenModelScopeIsRefused(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"other"}}))
	w := askFrom(t, s, "127.0.0.1:1234")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), gateway.TokenModelDenied) {
		t.Fatalf("model scope: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("a scope refusal must not reach the upstream: %d", len(*seen))
	}
}

// TestTokenAddressScopeIsRefused pins the address limit.
func TestTokenAddressScopeIsRefused(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, AllowIPs: []string{"10.0.0."}}))
	w := askFrom(t, s, "192.168.1.9:5000")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), gateway.TokenAddressDenied) {
		t.Fatalf("address scope: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("an address refusal must not reach the upstream: %d", len(*seen))
	}
	// The declared range still works.
	s2 := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, AllowIPs: []string{"10.0.0."}}))
	if w := askFrom(t, s2, "10.0.0.42:5000"); w.Code != http.StatusOK {
		t.Fatalf("a declared range must be admitted: %d %q", w.Code, w.Body.String())
	}
}

// TestTokenBudgetCountsRecordedSpend pins the budget: the recorded spend is
// read from the journal, so once it reaches the allowance the next request is a
// 429 with a Retry-After, and the upstream is not contacted again.
func TestTokenBudgetCountsRecordedSpend(t *testing.T) {
	// The stub reports 4 input + 2 output tokens, so a budget of 10 is spent by
	// the second successful request.
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	}))
	defer up.Close()
	s := newTestServer(t, tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, Budget: 10}))

	if w := askFrom(t, s, "127.0.0.1:1"); w.Code != http.StatusOK {
		t.Fatalf("first request: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Usage == nil {
		t.Fatalf("the first request must record usage: %+v", entries)
	}
	if got := entries[0].Usage["input"] + entries[0].Usage["output"]; got != 6 {
		t.Fatalf("the stub must record 6 tokens, not %d", got)
	}
	// Second request still fits (6 < 10) and pushes the total to 12.
	if w := askFrom(t, s, "127.0.0.1:1"); w.Code != http.StatusOK {
		t.Fatalf("second request: %d %q", w.Code, w.Body.String())
	}
	// Now the recorded spend is past the allowance.
	w := askFrom(t, s, "127.0.0.1:1")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("a spent budget must be a 429: %d %q", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("a budget refusal must say when to come back")
	}
	if len(reconcile(t, s)) != 2 {
		t.Fatal("a refused request must not be recorded as served")
	}
}

// TestTokenBudgetSurvivesARestart pins the reason the spend comes from the
// journal: a fresh server over the same ledger must not see an unspent budget.
func TestTokenBudgetSurvivesARestart(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`)
	}))
	defer up.Close()
	cfg := tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, Budget: 5})
	journal, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := New(cfg, journal, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	if w := askFrom(t, first, "127.0.0.1:1"); w.Code != http.StatusOK {
		t.Fatalf("first request: %d", w.Code)
	}
	// A new process over the same journal: the spend is still there.
	second, err := New(cfg, journal, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	if w := askFrom(t, second, "127.0.0.1:1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a restart must not hand the budget back: %d %q", w.Code, w.Body.String())
	}
}
