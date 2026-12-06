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

// TestStreamFailureAfterPartialBodyIsNeverRetried pins one of GW-12's retry
// exclusions: something already sent to the client must not be sent again.
//
// The four retry exclusions in the requirement are: a tool delta already
// emitted, part of a body already streamed, an attempt already billed, and a
// request already cancelled. Only the first-byte case had a test before this
// one — the four cases above are about what happens *after* bytes have left,
// and nothing asserted that the handler stops there. A failure classified as
// transient would otherwise look retryable by class alone, and the client would
// receive a second copy of the answer or a replayed tool call.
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

// TestStreamFailureAfterToolDeltaIsNeverRetried pins the retry exclusion the
// requirement names first and nothing asserted before this: a tool delta that
// has already reached the client must not be replayed.
//
// The partial-body case beside this one covers text, and text and a tool call
// travel as different frames: a tool delta carries the call id and arguments,
// so a retry would hand the caller a second call it may execute twice. The
// exclusion cannot be inferred from the text case — the assertion has to name
// the tool frame, otherwise a regression that only drops tool deltas would
// still pass.
// TestStreamFailureAfterToolDeltaIsNeverRetried pins the retry exclusion the
// requirement names first: a tool delta that has already reached the client
// must not be replayed.
//
// Two members are on purpose. With one member the retry budget already caps
// calls at one, so `calls == 1` would hold even if the handler wrongly decided
// to retry — a single-member probe cannot tell the two apart (verified: three
// different mutants still passed). Here beta is a healthy upstream that would
// answer if the request were retried, so `calls` on alpha is the actual
// decision, and beta's zero count proves the request never moved on.
//
// Text and a tool call travel as different frames: a tool delta carries the
// call id and arguments, so a replay would hand the caller a second call it
// may execute twice. The text case beside this one cannot stand in for it.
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
