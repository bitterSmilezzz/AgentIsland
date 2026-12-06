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
