package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// streamAsk is chatAsk with streaming on: the reply is an event stream, so the
// handler takes the SSE branch rather than the JSON one.
const streamAsk = "{\"model\":\"m\",\"stream\":true,\"max_tokens\":8,\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}"

// A truncated reply can leave the client with text that must not be replayed.
func TestStreamFailureAfterPartialBodyIsNeverRetried(t *testing.T) {
	var calls int
	// The upstream sends one real delta, then closes without its terminator. The
	// client has already seen text, so this is exactly the "part of a body already
	// streamed" case: retrying would deliver a second beginning of an answer.
	truncating := probeWithHandler(t, "truncating", func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Returning here ends the response without a terminator — the shape a
		// dropped upstream connection produces.
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{truncating}, gateway.StrategyOrder))
	w := ask(t, s, streamAsk)

	// The bytes that already left must be handed on: withholding them would be a
	// second failure, not a retry.
	if !strings.Contains(w.Body.String(), "half") {
		t.Fatalf("the delta that was already streamed must reach the client: %q", w.Body.String())
	}
	// The truncated stream must not be finished off as if it were complete.
	if strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("a truncated stream must not be terminated as complete: %q", w.Body.String())
	}
	// And above all: the upstream must be asked exactly once. This is the
	// assertion the requirement's exclusion is about — a retry here would replay
	// the tool delta and re-bill the tokens already spent.
	if calls != 1 {
		t.Fatalf("a failure after bytes were sent must not be retried: calls=%d", calls)
	}
	// The ledger records the attempt as interrupted, not failed-then-retried: one
	// attempt, one record.
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("one attempt must be one ledger record: %d %+v", len(entries), entries)
	}
	if entries[0].Status != ledger.StatusInterrupted {
		t.Fatalf("a truncated stream is interrupted, not %q", entries[0].Status)
	}
}

// A tool delta already handed to the client must not be replayed to it. Two
// upstreams make it possible to distinguish a stopped request from a failover.
func TestStreamFailureAfterToolDeltaIsNeverRetried(t *testing.T) {
	var textCalls, betaCalls int
	alpha := probeWithHandler(t, "alpha", func(w http.ResponseWriter, r *http.Request) {
		textCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_7\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"id\\\":\\\"4\\\"}\"}}]}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// End without a terminator: the upstream dropped after the tool delta.
	})
	beta := probeWithHandler(t, "beta", func(w http.ResponseWriter, r *http.Request) {
		betaCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"second\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyOrder))
	w := ask(t, s, streamAsk)
	// The tool delta that already left must be handed on, not withheld.
	for _, want := range []string{"call_7", "lookup"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("the tool delta that was already streamed must reach the client: missing %q in %q", want, w.Body.String())
		}
	}
	if strings.Contains(w.Body.String(), "[DONE]") || strings.Contains(w.Body.String(), "second") {
		t.Fatalf("a truncated stream must not be continued or finished off: %q", w.Body.String())
	}
	if textCalls != 1 {
		t.Fatalf("the failing member must be asked exactly once: %d", textCalls)
	}
	if betaCalls != 0 {
		t.Fatalf("a failure after a tool delta must not fail over to another member: beta calls=%d", betaCalls)
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("one attempt must be one ledger record: %d %+v", len(entries), entries)
	}
}

// A complete usage frame can arrive before an incomplete stream ends. Those
// tokens still count as spend, and sending the request again would spend twice.
func TestStreamFailureAfterReportedUsageIsNeverRetried(t *testing.T) {
	primary := probeWithHandler(t, "primary", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sse(`data: {"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}}`)))
	})
	backup := probeWithHandler(t, "backup", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sse(`data: {"choices":[{"delta":{"content":"fallback"}}]}`, "data: [DONE]")))
	})
	cfg := selectionConfig([]*upstreamProbe{primary, backup}, gateway.StrategyOrder)
	cfg.Tokens[0].Budget = 11
	s := newTestServer(t, cfg)
	w := ask(t, s, streamAsk)
	if primary.count() != 1 || backup.count() != 0 {
		t.Fatalf("reported usage must stop retries: primary=%d backup=%d", primary.count(), backup.count())
	}
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("the interrupted response must stay incomplete: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Status != ledger.StatusInterrupted {
		t.Fatalf("the attempt must have one interrupted record: %+v", entries)
	}
	usage := entries[0].Usage
	if usage["input"] != 8 || usage["output"] != 3 {
		t.Fatalf("the interrupted attempt must keep its measured usage: %+v", usage)
	}

	next := ask(t, s, streamAsk)
	if next.Code != http.StatusTooManyRequests || strings.TrimSpace(next.Body.String()) != gateway.TokenBudgetExceeded {
		t.Fatalf("interrupted usage must spend the token budget: %d %q", next.Code, next.Body.String())
	}
	if primary.count() != 1 || backup.count() != 0 || len(reconcile(t, s)) != 1 {
		t.Fatal("the budget refusal must not reach an upstream or add a ledger record")
	}
}
