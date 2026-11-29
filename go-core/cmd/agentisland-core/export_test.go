package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// TestGatewayExportPostsMeasuredReadings is the end-to-end shape: a journal on
// disk, an endpoint that records the body, and the metrics that arrive.
func TestGatewayExportPostsMeasuredReadings(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	// Two completed requests (10ms and 20ms), one failure, one interrupted.
	for i, model := range []string{"ok", "ok", "bad"} {
		id := ledger.NewID("export", string(rune('a'+i)))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: model, Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		status := ledger.StatusOK
		if model == "bad" {
			status = ledger.StatusFailed
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: status,
			DurationMS: int64(10 * (i + 1)), Usage: map[string]int64{"input": 100, "output": 20}}); err != nil {
			t.Fatal(err)
		}
	}
	orphan := ledger.NewID("export", "orphan")
	if err := journal.WriteIntent(ledger.Intent{ID: orphan, AtMS: 1, Token: "local", Model: "ok", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}

	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = body
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	out, code, err := captureStdout(func() int {
		return runGatewayExport([]string{"--state-dir", state, "--endpoint", srv.URL, "--now", "1700000000000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("export: code=%d err=%v out=%s", code, err, out)
	}
	if len(received) == 0 {
		t.Fatal("nothing was posted")
	}
	var payload map[string]any
	if err := json.Unmarshal(received, &payload); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	text := string(received)
	for _, want := range []string{
		"agentisland.gateway.requests", "agentisland.gateway.errors",
		"agentisland.gateway.interrupted", "agentisland.gateway.p95_ms",
		"1700000000000000000",
	} {
		if !contains(text, want) {
			t.Fatalf("payload must carry %q: %s", want, text)
		}
	}
}

// TestGatewayExportOmitsUnmeasuredPercentile pins that an empty journal does
// not report a zero latency.
func TestGatewayExportOmitsUnmeasuredPercentile(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if _, err := ledger.New(filepath.Join(state, "ledger")); err != nil {
		t.Fatal(err)
	}
	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = body
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if code := runGatewayExport([]string{"--state-dir", state, "--endpoint", srv.URL}); code != 0 {
		t.Fatalf("export: %d", code)
	}
	if contains(string(received), "agentisland.gateway.p95_ms") {
		t.Fatalf("an unmeasured percentile must not be sent: %s", received)
	}
}

// TestGatewayExportRejectsBadInvocation keeps misuse apart from a runtime
// failure: a bad endpoint is exit 2, an unreachable one is exit 1.
func TestGatewayExportRejectsBadInvocation(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	for _, args := range [][]string{
		{"--state-dir", state},
		{"--endpoint", "https://example.com/v1/metrics"},
		{"--state-dir", state, "--endpoint", "http://example.com/v1/metrics"},
		{"--state-dir", state, "--endpoint", "not a url"},
	} {
		if code := runGatewayExport(args); code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOfStr(haystack, needle) >= 0)
}

func indexOfStr(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
