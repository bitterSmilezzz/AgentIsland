package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway"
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

// exportedGauge reads one gauge value out of an OTLP payload.
func exportedGauge(t *testing.T, payload, name string) (float64, bool) {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(payload), &root); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	resources, _ := root["resourceMetrics"].([]any)
	for _, resource := range resources {
		entry, _ := resource.(map[string]any)
		scopes, _ := entry["scopeMetrics"].([]any)
		for _, scope := range scopes {
			scopeMap, _ := scope.(map[string]any)
			metrics, _ := scopeMap["metrics"].([]any)
			for _, metric := range metrics {
				metricMap, _ := metric.(map[string]any)
				if metricMap["name"] != name {
					continue
				}
				gauge, _ := metricMap["gauge"].(map[string]any)
				points, _ := gauge["dataPoints"].([]any)
				if len(points) == 0 {
					return 0, false
				}
				point, _ := points[0].(map[string]any)
				value, ok := point["asDouble"].(float64)
				return value, ok
			}
		}
	}
	return 0, false
}

// TestGatewayExportExcludesCacheAvoidedUsage pins what travels to a collector:
// the tokens actually spent, not the tokens a hit avoided.
//
// One upstream call of 100+20 tokens, plus the same answer served from cache.
// Exporting both would report 240 tokens for a request that cost 120, and the
// dashboard would then disagree with the bill for the same period.
func TestGatewayExportExcludesCacheAvoidedUsage(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for i, upstream := range []string{"up", gateway.CacheUpstreamSentinel} {
		id := ledger.NewID("export-cache", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: upstream}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK,
			Usage: map[string]int64{"input": 100, "output": 20}}); err != nil {
			t.Fatal(err)
		}
	}
	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if code := runGatewayExport([]string{"--state-dir", state, "--endpoint", srv.URL}); code != 0 {
		t.Fatalf("export: %d", code)
	}
	tokens, ok := exportedGauge(t, string(received), "agentisland.tokens.total")
	if !ok {
		t.Fatalf("the payload must carry the token total: %s", received)
	}
	if tokens != 120 {
		t.Fatalf("only spent tokens travel: got %v, want 120", tokens)
	}
}

// TestGatewayExportExcludesCacheHitsFromLatency pins the exported percentile the
// same way the CLI does: a cache hit spent no time upstream, so its recorded 0
// is not a latency reading.
//
// The fixture is deliberately cache-heavy (100 hits to two real requests). A
// couple of zeros among a couple of hundred-millisecond readings leaves p95 at
// 100 either way, so a small fixture would pass without proving anything: the
// 95th percentile only lands on a zero once the zeros are the majority.
func TestGatewayExportExcludesCacheHitsFromLatency(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(upstream string, duration int64, suffix string) {
		id := ledger.NewID("export-latency", upstream, suffix)
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: upstream}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: duration}); err != nil {
			t.Fatal(err)
		}
	}
	write("up", 100, "a")
	write("up", 100, "b")
	for i := 0; i < 100; i++ {
		write(gateway.CacheUpstreamSentinel, 0, fmt.Sprint(i))
	}
	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if code := runGatewayExport([]string{"--state-dir", state, "--endpoint", srv.URL}); code != 0 {
		t.Fatalf("export: %d", code)
	}
	p95, ok := exportedGauge(t, string(received), "agentisland.gateway.p95_ms")
	if !ok {
		t.Fatalf("the payload must carry a measured p95: %s", received)
	}
	if p95 != 100 {
		t.Fatalf("a cache hit is not a latency reading: p95=%v, want 100", p95)
	}
}

// TestGatewayExportCarriesRequestAttemptCounts pins the exported denominators:
// one client request with two attempts, plus one unlinked legacy record.
func TestGatewayExportCarriesRequestAttemptCounts(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	const requestID = "req-export"
	for attempt, status := range []ledger.Status{ledger.StatusFailed, ledger.StatusOK} {
		id := ledger.NewID(requestID, fmt.Sprint(attempt+1))
		if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempt + 1, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: 100}); err != nil {
			t.Fatal(err)
		}
	}
	legacy := ledger.NewID("legacy-export")
	if err := journal.WriteIntent(ledger.Intent{ID: legacy, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: legacy, Status: ledger.StatusOK, DurationMS: 50}); err != nil {
		t.Fatal(err)
	}
	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if code := runGatewayExport([]string{"--state-dir", state, "--endpoint", srv.URL}); code != 0 {
		t.Fatalf("export: %d", code)
	}
	for _, want := range []struct {
		name  string
		value float64
	}{
		{"agentisland.gateway.recorded_requests", 1},
		{"agentisland.gateway.recorded_attempts", 2},
		{"agentisland.gateway.unlinked_entries", 1},
	} {
		got, ok := exportedGauge(t, string(received), want.name)
		if !ok {
			t.Fatalf("the payload must carry %s: %s", want.name, received)
		}
		if got != want.value {
			t.Fatalf("%s: got %v, want %v", want.name, got, want.value)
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
