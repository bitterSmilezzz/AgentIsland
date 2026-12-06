package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// TestSingleCandidateRetriesBeforeTheFirstByte is GW-06's requirement
// ("首字节前重试"): a route with one member has nowhere to fail over to, so a
// retryable failure has to be retried on that member. Without this the only
// candidate's transient 503 reaches the client unchanged, which the requirement
// forbids.
func TestSingleCandidateRetriesBeforeTheFirstByte(t *testing.T) {
	// The upstream fails twice with a retryable status, then answers. Two retries
	// is exactly what gateway.MaxRetriesPerCandidate allows, so this case pins
	// both "retries happen" and "the budget is enough for two".
	var calls int
	recovering := probeWithHandler(t, "flaky", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= int(gateway.MaxRetriesPerCandidate) {
			http.Error(w, "transient", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered"}}]}`))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{recovering}, gateway.StrategyOrder))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "recovered") {
		t.Fatalf("a transient failure on the only candidate must be retried: %d %q (calls=%d)", w.Code, w.Body.String(), calls)
	}
	if calls != int(gateway.MaxRetriesPerCandidate)+1 {
		t.Fatalf("the retry budget must be spent exactly once per failure: calls=%d", calls)
	}
}

// TestSingleCandidateStopsAtTheRetryBudget keeps the retry from becoming an
// unbounded loop: when the only member keeps failing, the request ends after the
// first attempt plus the budget, and the client sees the failure.
func TestSingleCandidateStopsAtTheRetryBudget(t *testing.T) {
	// The request carries a deadline so a runaway retry loop cannot hang the
	// suite: without a bound, a budget bug shows up as a stuck test instead of a
	// failed assertion, which is much harder to read.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var calls int
	broken := probeWithHandler(t, "broken", func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "transient", http.StatusServiceUnavailable)
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{broken}, gateway.StrategyOrder))
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatAsk)).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code == http.StatusOK {
		t.Fatalf("an upstream that never recovers must not answer OK: %q", w.Body.String())
	}
	if calls > int(gateway.MaxRetriesPerCandidate)+1 {
		t.Fatalf("retries stop at the budget: calls=%d want at most %d", calls, int(gateway.MaxRetriesPerCandidate)+1)
	}
	entries := reconcile(t, s)
	// Every attempt is its own ledger record, so a reader can count how many
	// times the upstream was asked. A retry that wrote no record would hide the
	// cost it incurred.
	if len(entries) != calls {
		t.Fatalf("each attempt needs its own record: entries=%d calls=%d", len(entries), calls)
	}
	for _, e := range entries {
		if e.Status != ledger.StatusFailed {
			t.Fatalf("a failed attempt must not be recorded as a success: %+v", e)
		}
	}
}

// TestSingleCandidateDoesNotRetryARequestFailure pins the other half of the
// contract: a request-shaped status is the same answer everywhere, so resending
// it would only multiply the cost. This is the case a blanket "always retry"
// would break.
func TestSingleCandidateDoesNotRetryARequestFailure(t *testing.T) {
	var calls int
	refusing := probeWithHandler(t, "refusing", func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "bad request", http.StatusBadRequest)
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{refusing}, gateway.StrategyOrder))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a 400 travels to the client unchanged: %d", w.Code)
	}
	if calls != 1 {
		t.Fatalf("a request failure must not be retried: calls=%d", calls)
	}
}

// TestTwoCandidatesStillTryEachOnce guards the existing contract the selection
// tests pin: with two members the route fails over rather than retrying the
// first one. The single-candidate retry must not leak into multi-candidate
// routes, or a two-member route would multiply its upstream calls.
func TestTwoCandidatesStillTryEachOnce(t *testing.T) {
	var first, second int
	broken := probeWithHandler(t, "broken", func(w http.ResponseWriter, r *http.Request) {
		first++
		http.Error(w, "transient", http.StatusServiceUnavailable)
	})
	healthy := probeWithHandler(t, "healthy", func(w http.ResponseWriter, r *http.Request) {
		second++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"healthy"}}]}`))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{broken, healthy}, gateway.StrategyOrder))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK || second != 1 {
		t.Fatalf("the healthy member must answer once: %d second=%d", w.Code, second)
	}
	if first != 1 {
		t.Fatalf("a multi-candidate route must not retry the first member: first=%d", first)
	}
}

// TestFailedAttemptIsNeverBilled keeps GW-06's "不重复计费" honest at the one
// place it could break: the retry path writes a record for every attempt, and a
// failure record that carried usage would charge the caller for work the
// upstream never finished. The failing stub reports a usage envelope on purpose —
// a healthy upstream that returns no body cannot tell "we ignored it" from
// "there was nothing to ignore".
func TestFailedAttemptIsNeverBilled(t *testing.T) {
	var calls int
	// A retryable status with a usage envelope: the shape a proxy in front of the
	// upstream produces when it bills the attempt and then fails it.
	failing := probeWithHandler(t, "billed-failure", func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"overloaded","usage":{"prompt_tokens":900,"completion_tokens":100}}`))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{failing}, gateway.StrategyOrder))
	w := ask(t, s, chatAsk)
	if w.Code == http.StatusOK {
		t.Fatalf("a failing upstream must not answer OK: %q", w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != calls {
		t.Fatalf("every attempt needs its own record: entries=%d calls=%d", len(entries), calls)
	}
	for _, entry := range entries {
		if len(entry.Usage) != 0 {
			t.Fatalf("a failed attempt must record no billable usage: %+v", entry)
		}
	}
}
