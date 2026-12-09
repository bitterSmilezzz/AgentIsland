package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
)

// GW-06 asks for a backoff curve, and the contract today only fixes how many
// retries happen. What can be fixed without inventing a number is the case the
// peer already answered: when a 503 carries Retry-After, retrying immediately
// turns one blip into two back-to-back requests that the peer just asked us not
// to send.
func TestSingleCandidateWaitsForTheStatedRetryAfter(t *testing.T) {
	const wait = 150 * time.Millisecond
	var calls int
	var gaps []time.Duration
	last := time.Now()
	flaky := probeWithHandler(t, "slow-down", func(w http.ResponseWriter, r *http.Request) {
		calls++
		gaps = append(gaps, time.Since(last))
		last = time.Now()
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "transient", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered"}}]}`))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{flaky}, gateway.StrategyOrder))
	waited := 0
	s.retryWait = func(d time.Duration) {
		// The server waits through this hook so the case measures the decision, not
		// the clock: a real 1s wait would make the suite slow without proving more.
		waited++
		if d != time.Second {
			t.Fatalf("the wait must be the peer's stated 1s, got %v", d)
		}
		time.Sleep(wait)
	}
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "recovered") {
		t.Fatalf("the retry must still succeed after the wait: %d %q", w.Code, w.Body.String())
	}
	if calls != 2 {
		t.Fatalf("one retry after one failure, got %d calls", calls)
	}
	// Skipping the wait entirely would leave this at zero while still passing
	// every other assertion: the retry would happen, just immediately.
	if waited != 1 {
		t.Fatalf("the peer-stated wait must happen exactly once before the retry, got %d", waited)
	}

	_ = gaps
}

// The other half of the same rule: a peer that stated nothing gets no invented
// delay. Adding a fixed sleep here would be a number with no source, which is
// exactly what the project's own history warns about.
func TestSingleCandidateAddsNoDelayOfItsOwn(t *testing.T) {
	var calls int
	var waited []time.Duration
	flaky := probeWithHandler(t, "no-hint", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "transient", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered"}}]}`))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{flaky}, gateway.StrategyOrder))
	s.retryWait = func(d time.Duration) { waited = append(waited, d) }
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK {
		t.Fatalf("the retry must succeed: %d %q", w.Code, w.Body.String())
	}
	if len(waited) != 0 {
		t.Fatalf("a peer that stated no wait must not be given one by us: %v", waited)
	}
}
