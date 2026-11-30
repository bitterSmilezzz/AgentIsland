package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// cacheConfig builds a config with the cache at the given state.
func cacheConfig(upstreamURL string, enabled bool, entries int) config.Config {
	c := testConfig(upstreamURL)
	c.Cache = config.Cache{Enabled: enabled, MaxEntries: entries}
	return c
}

// TestCacheSecondRequestDoesNotReachUpstream is the point of the cache: the same
// request twice must cost one upstream call, and the client must get the same
// answer both times.
func TestCacheSecondRequestDoesNotReachUpstream(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, cacheConfig(up.URL, true, 8))
	first := ask(t, s, chatAsk)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %q", first.Code, first.Body.String())
	}
	second := ask(t, s, chatAsk)
	if second.Code != http.StatusOK {
		t.Fatalf("second: %d %q", second.Code, second.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the second request must be served from cache: %d upstream calls", len(*seen))
	}
	if second.Body.String() != first.Body.String() {
		t.Fatalf("the cached answer must be the same bytes: first=%q second=%q", first.Body.String(), second.Body.String())
	}
	if second.Header().Get("X-AgentIsland-Cache") != "hit" {
		t.Fatal("a hit must say so, so a caller can tell why it was fast")
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("both requests need a record: %+v", entries)
	}
}

// TestCacheDifferentBodyIsAMiss keeps exactness at the ingress: one changed byte
// means another upstream call.
func TestCacheDifferentBodyIsAMiss(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, cacheConfig(up.URL, true, 8))
	ask(t, s, chatAsk)
	other := strings.Replace(chatAsk, "hi", "hello", 1)
	ask(t, s, other)
	if len(*seen) != 2 {
		t.Fatalf("a different body must reach the upstream: %d", len(*seen))
	}
}

// TestCacheDisabledNeverServes keeps the switch honest.
func TestCacheDisabledNeverServes(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, cacheConfig(up.URL, false, 8))
	ask(t, s, chatAsk)
	ask(t, s, chatAsk)
	if len(*seen) != 2 {
		t.Fatalf("a disabled cache must not serve: %d", len(*seen))
	}
	if s.cache != nil {
		t.Fatalf("a disabled cache must not be constructed")
	}
}

// TestCacheNeverStoresAStream pins the boundary: a streamed reply is not the
// answer to the request, it is a sequence of frames.
//
// The stored-bytes assertion alone is not enough to prove the stream exclusion:
// the stream path never produces a cacheable body in the first place, so
// removing the "not a stream" condition would still store nothing. The bypass
// check below states the condition directly — a streaming request must not even
// look in the cache — which is the behaviour a wrong implementation would change.
func TestCacheNeverStoresAStream(t *testing.T) {
	wire := sse(
		`data: {"choices":[{"delta":{"content":"Hi"},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, wire)
	}))
	defer up.Close()
	s := newTestServer(t, cacheConfig(up.URL, true, 8))
	streamBody := `{"model":"m","stream":true,"max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`
	if w := ask(t, s, streamBody); w.Code != http.StatusOK {
		t.Fatalf("stream: %d %q", w.Code, w.Body.String())
	}
	if s.cache.Len() != 0 {
		t.Fatalf("a stream must not be stored: %d", s.cache.Len())
	}
	// And a stream must not be *served* from the cache either. The seed uses the
	// exact bytes the server would key on (the request body after redaction,
	// which under No-Redact is the body itself), so removing the stream
	// exclusion makes this lookup hit and the assertion below fail.
	seed := gateway.NewCacheKey("up", "m", "chat", []byte(streamBody))
	s.cache.Store(seed, []byte("cached"), s.cacheRevision(), 1)
	if w := ask(t, s, streamBody); w.Code != http.StatusOK || w.Header().Get("X-AgentIsland-Cache") == "hit" {
		t.Fatalf("a stream must never be answered from cache: %d %q", w.Code, w.Header().Get("X-AgentIsland-Cache"))
	}
	if s.cache.Len() != 1 {
		t.Fatalf("the stream must not add an entry: %d", s.cache.Len())
	}
}

// TestCacheBypassHeaderKeepsACallOut pins the escape hatch: a caller that must
// see a fresh answer can say so.
func TestCacheBypassHeaderKeepsACallOut(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, cacheConfig(up.URL, true, 8))
	bypass := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatAsk))
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set("X-AgentIsland-No-Redact", "1")
		r.Header.Set("X-AgentIsland-No-Cache", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := bypass(); w.Code != http.StatusOK {
		t.Fatalf("bypass: %d", w.Code)
	}
	if w := bypass(); w.Code != http.StatusOK {
		t.Fatalf("bypass again: %d", w.Code)
	}
	if len(*seen) != 2 {
		t.Fatalf("a bypassed request must reach the upstream every time: %d", len(*seen))
	}
}

var _ = gateway.CachePolicy{}
var _ = ledger.StatusOK

// A configuration change must invalidate stored answers: the same request
// bytes can route to a different upstream afterwards, so a hit would serve
// an answer this configuration does not produce. Describe counted collections,
// so swapping an upstream URL kept the label and the cache kept serving.
func TestCacheIsInvalidatedByAConfigChange(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	first, firstSeen := upstreamRecorder(t)
	cfg := testConfig(first.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8}
	s := newTestServer(t, cfg)
	if w := ask(t, s, body); w.Code != http.StatusOK {
		t.Fatalf("first: %d %q", w.Code, w.Body.String())
	}
	if len(*firstSeen) != 1 {
		t.Fatalf("first call must reach the upstream once: %d", len(*firstSeen))
	}
	// The same server with a configuration whose upstream URL differs but whose
	// collection counts are identical. Describe cannot tell these apart.
	second, secondSeen := upstreamRecorder(t)
	changed := cfg
	changed.Upstreams = []config.Upstream{{Name: "up", BaseURL: second.URL, AuthRef: "ENV:TEST", Models: []string{"m"}}}
	if err := s.ApplyConfig(changed); err != nil {
		t.Fatal(err)
	}
	if w := ask(t, s, body); w.Code != http.StatusOK {
		t.Fatalf("second: %d %q", w.Code, w.Body.String())
	}
	// The old entry must not be served: this call has to reach the new upstream.
	if len(*secondSeen) != 1 {
		t.Fatalf("the changed configuration must call its own upstream once: %d", len(*secondSeen))
	}
	if len(*firstSeen) != 1 {
		t.Fatalf("the old upstream must not be called again: %d", len(*firstSeen))
	}
	// And the answer just fetched under the new configuration is cacheable again.
	if w := ask(t, s, body); w.Header().Get("X-AgentIsland-Cache") != "hit" {
		t.Fatalf("the new entry should be served from cache: %q", w.Header().Get("X-AgentIsland-Cache"))
	}
}

// A route or member change must be refused: the selector carries runtime
// state (rounds, cooldowns, consecutive failures) and rebuilding it would
// silently reset a health window the operator just earned.
func TestApplyConfigRefusesRoutingChanges(t *testing.T) {
	up, _ := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	s := newTestServer(t, cfg)
	changed := cfg
	changed.Routes = []config.Route{{Model: "m", Strategy: gateway.StrategyRotate, Members: []string{"up"}}}
	if err := s.ApplyConfig(changed); !errors.Is(err, ErrRoutingRequiresRestart) {
		t.Fatalf("a strategy change must be refused: %v", err)
	}
	// The server must still serve with its original configuration.
	if w := ask(t, s, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("the server must keep serving after a refused apply: %d %q", w.Code, w.Body.String())
	}
}

// An upstream URL change keeps the same routing shape, so it can be applied
// without rebuilding the selector.
func TestApplyConfigAcceptsUpstreamChange(t *testing.T) {
	first, _ := upstreamRecorder(t)
	second, _ := upstreamRecorder(t)
	cfg := testConfig(first.URL)
	s := newTestServer(t, cfg)
	changed := cfg
	changed.Upstreams = []config.Upstream{{Name: "up", BaseURL: second.URL, AuthRef: "ENV:TEST", Models: []string{"m"}}}
	if err := s.ApplyConfig(changed); err != nil {
		t.Fatalf("an upstream URL change must be accepted: %v", err)
	}
	if w := ask(t, s, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
}

// A hot apply must fail before touching state when a credential cannot be
// resolved: the server would otherwise accept a config that fails only when
// the first request tries that upstream.
func TestApplyConfigRefusesUnresolvableCredential(t *testing.T) {
	up, _ := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	journal, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A resolver that refuses one reference and accepts the rest, like a
	// keychain that does not hold the newly configured key.
	s, err := New(cfg, journal, func(ref string) (string, error) {
		if ref == "ENV:MISSING" {
			return "", errors.New("reference not found")
		}
		return "secret", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	before := s.cacheRevision()
	changed := cfg
	changed.Upstreams = []config.Upstream{{Name: "up", BaseURL: up.URL, AuthRef: "ENV:MISSING", Models: []string{"m"}}}
	if err := s.ApplyConfig(changed); err == nil {
		t.Fatal("an unresolvable credential must be refused")
	}
	if s.cacheRevision() != before {
		t.Fatal("a refused apply changed the running configuration")
	}
	if w := ask(t, s, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("the server must keep serving its old config: %d %q", w.Code, w.Body.String())
	}
}
