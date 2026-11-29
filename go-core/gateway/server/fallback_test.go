package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// clockAt returns a controllable clock and an advance function.
func clockAt(start time.Time) (func() time.Time, func(time.Duration)) {
	now := start
	return func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }
}

// throttleProbe answers 429 with a stated Retry-After until it is told to
// recover, so the cooldown window can be asserted without real time passing.
func throttleProbe(t *testing.T, name, retryAfter string) (*upstreamProbe, func()) {
	t.Helper()
	var throttled = true
	p := &upstreamProbe{name: name}
	p.handler = func(w http.ResponseWriter, r *http.Request) {
		if throttled {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, "{\"id\":\"%s\",\"choices\":[{\"message\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}", name)
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p, func() { throttled = false }
}

// TestThrottledMemberServesItsCooldown pins the Retry-After rule: the throttle
// is honoured for the stated window, and the member comes back afterwards.
// The clock is injected, so this asserts the window itself rather than waiting.
func TestThrottledMemberServesItsCooldown(t *testing.T) {
	now, advance := clockAt(time.Unix(1_700_000_000, 0))
	throttled, recover := throttleProbe(t, "throttled", "2")
	other := newProbe(t, "other", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{throttled, other}, gateway.StrategyOrder))
	s.now = now
	s.selection.clock(s.now)

	// First request: the strategy picks the throttled member, which answers 429.
	// The request fails over, and the member is cooled for the stated window.
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a 429 must fail over: %d %q", w.Code, w.Body.String())
	}
	if throttled.count() != 1 || other.count() != 1 {
		t.Fatalf("both members are tried once: throttled=%d other=%d", throttled.count(), other.count())
	}
	if !s.selection.cooled("m", 0) {
		t.Fatal("a 429 with Retry-After must cool the member")
	}
	// Inside the window the throttled member is skipped: no further requests.
	recover()
	for i := 0; i < 3; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("inside the window the healthy member answers: %d", w.Code)
		}
	}
	if throttled.count() != 1 {
		t.Fatalf("a cooled member must not be tried: %d", throttled.count())
	}
	// Past the window it is selectable again, and it now answers normally.
	advance(3 * time.Second)
	if s.selection.cooled("m", 0) {
		t.Fatal("the window has ended")
	}
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("recovered member: %d", w.Code)
	}
	if throttled.count() != 2 {
		t.Fatalf("the member must be tried again after its window: %d", throttled.count())
	}
}

// TestConsecutiveFailuresEvictForOneWindow pins the eviction threshold: one
// failure is not enough, the threshold is, and a success clears the count.
func TestConsecutiveFailuresEvictForOneWindow(t *testing.T) {
	now, advance := clockAt(time.Unix(1_700_000_000, 0))
	broken := &upstreamProbe{name: "broken"}
	broken.handler = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}
	broken.srv = httptest.NewServer(http.HandlerFunc(broken.serve))
	t.Cleanup(broken.srv.Close)
	healthy := newProbe(t, "healthy", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{broken, healthy}, gateway.StrategyRotate))
	s.now = now
	s.selection.clock(s.now)
	s.cooldownWindow = time.Second

	// Three requests, each one failing over: that is three consecutive failures
	// against the broken member, which reaches the threshold.
	for i := 0; i < failureThreshold; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("request %d must fail over: %d", i, w.Code)
		}
	}
	if !s.selection.cooled("m", decisionIndex(t, s, "broken")) {
		t.Fatalf("the threshold must evict the member: failures=%v", s.selection.routes["m"].failures)
	}
	count := broken.count()
	for i := 0; i < 2; i++ {
		ask(t, s, chatAsk)
	}
	if broken.count() != count {
		t.Fatalf("an evicted member must be skipped: %d -> %d", count, broken.count())
	}
	advance(2 * time.Second)
	if s.selection.cooled("m", decisionIndex(t, s, "broken")) {
		t.Fatal("the eviction window has ended")
	}
}

// TestSuccessClearsConsecutiveFailures pins "consecutive": a member that fails
// once and then succeeds must not accumulate its way to eviction.
func TestSuccessClearsConsecutiveFailures(t *testing.T) {
	s := newTestServer(t, selectionConfig([]*upstreamProbe{newProbe(t, "alpha", 1, 1)}, gateway.StrategyOrder))
	state := s.selection.routes["m"]
	// Both observations go through observe, which is the single place that
	// decides what counts: asserting the helper directly would leave "a success
	// clears the count" unproven on the path that actually runs.
	s.selection.observe("m", 0, ledger.StatusFailed, "http_502", false, true, nil)
	if state.failures[0] != 1 {
		t.Fatalf("one failure is counted: %v", state.failures)
	}
	s.selection.observe("m", 0, ledger.StatusOK, "", false, true, nil)
	if state.failures[0] != 0 {
		t.Fatalf("a success clears the consecutive count: %v", state.failures)
	}
	// A local refusal and an abandoned request are neither, so the count stays.
	s.selection.observe("m", 0, ledger.StatusFailed, "http_502", false, true, nil)
	s.selection.observe("m", 0, ledger.StatusFailed, "credential_missing", false, true, nil)
	if state.failures[0] != 1 {
		t.Fatalf("a local refusal must not advance the count: %v", state.failures)
	}
}

// TestClientCancelDoesNotCool pins the boundary: a request the client abandoned
// says nothing about the member, so it earns no cooldown.
func TestClientCancelDoesNotCool(t *testing.T) {
	s := newTestServer(t, selectionConfig([]*upstreamProbe{newProbe(t, "alpha", 1, 1)}, gateway.StrategyOrder))
	s.selection.observe("m", 0, ledger.StatusFailed, "upstream_connection", true, true, nil)
	if s.selection.routes["m"].failures[0] != 0 {
		t.Fatalf("a cancelled request must not count: %v", s.selection.routes["m"].failures)
	}
	if s.selection.cooled("m", 0) {
		t.Fatal("a cancelled request must not cool the member")
	}
}

// decisionIndex finds a member's position by name, so a test states the member
// it means instead of hard-coding an order.
func decisionIndex(t *testing.T, s *Server, name string) int {
	t.Helper()
	for i, member := range s.selection.routes["m"].members {
		if member.Name == name {
			return i
		}
	}
	t.Fatalf("member %q is not on the route", name)
	return -1
}
