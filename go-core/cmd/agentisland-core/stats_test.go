package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// TestGatewayStatsReadsRecordedDurations is the end-to-end shape: a journal on
// disk, and the percentiles that come out of it.
func TestGatewayStatsReadsRecordedDurations(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	// Ten completed requests from 10ms to 100ms, plus one interrupted request
	// that must stay out of the sample set.
	for i := 1; i <= 10; i++ {
		id := ledger.NewID("stats", string(rune('a'+i)))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: int64(i * 10)}); err != nil {
			t.Fatal(err)
		}
	}
	interrupted := ledger.NewID("stats", "orphan")
	if err := journal.WriteIntent(ledger.Intent{ID: interrupted, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}

	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v", code, err)
	}
	var result struct {
		Requests    int  `json:"requests"`
		OK          int  `json:"ok"`
		Interrupted int  `json:"interrupted"`
		Measured    bool `json:"measured"`
		Percentiles []struct {
			Percentile float64 `json:"percentile"`
			ValueMS    int64   `json:"value_ms"`
		} `json:"percentiles"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	if result.Requests != 11 || result.OK != 10 || result.Interrupted != 1 {
		t.Fatalf("counts: %+v", result)
	}
	if !result.Measured {
		t.Fatal("there is data, so the rates are measured")
	}
	// p50 of 10..100 is 50, p95 is 100. If the interrupted entry had entered the
	// sample set as a zero, p50 would be 40 and p95 would be 90.
	byPercentile := map[float64]int64{}
	for _, q := range result.Percentiles {
		byPercentile[q.Percentile] = q.ValueMS
	}
	if byPercentile[50] != 50 {
		t.Fatalf("p50 must ignore the unfinished request: %v", byPercentile)
	}
	if byPercentile[95] != 100 {
		t.Fatalf("p95: %v", byPercentile)
	}
}

// TestGatewayStatsExcludesCacheHitsFromLatency pins that a cache hit cannot be
// read as a fast request.
//
// A hit records DurationMS 0 because no upstream call happened — the zero is
// "nothing was measured", not "it took no time". Feeding it into the duration
// sample makes the median of two 100ms requests and two hits report 0ms, which
// is the same mistake as counting an interrupted request as fast.
func TestGatewayStatsExcludesCacheHitsFromLatency(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		id := ledger.NewID("latency", "up", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: 100}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		id := ledger.NewID("latency", gateway.CacheUpstreamSentinel, fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: gateway.CacheUpstreamSentinel}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: 0}); err != nil {
			t.Fatal(err)
		}
	}
	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v", code, err)
	}
	var result struct {
		Requests    int `json:"requests"`
		Percentiles []struct {
			Percentile float64 `json:"percentile"`
			ValueMS    int64   `json:"value_ms"`
		} `json:"percentiles"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	// All four records were served requests, so the count still includes the hits.
	if result.Requests != 4 {
		t.Fatalf("a hit is still a served request: %+v", result)
	}
	for _, q := range result.Percentiles {
		if q.Percentile == 50 && q.ValueMS != 100 {
			t.Fatalf("a cache hit must not enter the latency sample: p50=%d", q.ValueMS)
		}
	}
}

// TestGatewayStatsSeparatesRequestsFromAttempts pins the two denominators on the
// CLI surface: a failover is one request with two attempts, and the counts
// agree with the ledger instead of adding up to three.
func TestGatewayStatsSeparatesRequestsFromAttempts(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	const requestID = "req-1"
	for attempt, status := range []ledger.Status{ledger.StatusFailed, ledger.StatusOK} {
		id := ledger.NewID(requestID, fmt.Sprint(attempt+1))
		if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempt + 1, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: int64(100 * (attempt + 1))}); err != nil {
			t.Fatal(err)
		}
	}
	// One legacy record with no request id: it cannot be linked and must be
	// reported apart rather than silently counted as another request.
	legacy := ledger.NewID("legacy")
	if err := journal.WriteIntent(ledger.Intent{ID: legacy, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: legacy, Status: ledger.StatusOK, DurationMS: 50}); err != nil {
		t.Fatal(err)
	}
	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v", code, err)
	}
	var result struct {
		Requests         int `json:"requests"`
		RecordedRequests int `json:"recorded_requests"`
		RecordedAttempts int `json:"recorded_attempts"`
		UnlinkedEntries  int `json:"unlinked_entries"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	// Existing counts stay entry-based so earlier readers do not change meaning.
	if result.Requests != 3 {
		t.Fatalf("the journal holds three entries: %+v", result)
	}
	if result.RecordedRequests != 1 || result.RecordedAttempts != 2 || result.UnlinkedEntries != 1 {
		t.Fatalf("one request, two attempts, one unlinked record: %+v", result)
	}
}

// TestGatewayStatsModelFilterPrecedesCounts pins the filter order: counts, the
// request/attempt denominators and the window anchor all describe the same
// scope. Counting before filtering would report requests the caller did not ask
// about.
func TestGatewayStatsModelFilterPrecedesCounts(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(model, requestID string, attempt int) {
		id := ledger.NewID(requestID, fmt.Sprint(attempt))
		if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempt, AtMS: 1, Token: "local", Model: model, Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: 10}); err != nil {
			t.Fatal(err)
		}
	}
	write("kept", "req-kept", 1)
	write("kept", "req-kept", 2)
	write("other", "req-other", 1)
	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state, "--model", "kept"})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v", code, err)
	}
	var result struct {
		Requests         int `json:"requests"`
		RecordedRequests int `json:"recorded_requests"`
		RecordedAttempts int `json:"recorded_attempts"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	if result.Requests != 2 || result.RecordedRequests != 1 || result.RecordedAttempts != 2 {
		t.Fatalf("the counts must describe only the asked-for model: %+v", result)
	}
}

// TestGatewayStatsReportsNotMeasured keeps an empty journal from looking
// healthy: no data is not a zero error rate.
func TestGatewayStatsReportsNotMeasured(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if _, err := ledger.New(filepath.Join(state, "ledger")); err != nil {
		t.Fatal(err)
	}
	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v", code, err)
	}
	var result struct {
		Measured  bool     `json:"measured"`
		ErrorRate *float64 `json:"error_rate"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	if result.Measured || result.ErrorRate != nil {
		t.Fatalf("an empty journal is not measured: %s", out)
	}
}

// TestGatewayStatsSlidingWindows pins the CLI surface of the sliding
// aggregate: each bucket reports its own percentiles, and the aggregate
// on top keeps all durations rather than averaging bucket percentiles.
func TestGatewayStatsSlidingWindows(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ at, dur int64 }{
		{1000, 10}, {1100, 20},
		{2100, 100}, {2200, 200},
	} {
		id := ledger.NewID("stats", fmt.Sprintf("%d", c.at))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: c.at, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: c.dur}); err != nil {
			t.Fatal(err)
		}
	}
	out, code, err := captureStdout(func() int {
		return runGatewayStats([]string{"--state-dir", state, "--window-ms", "1000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("stats: code=%d err=%v out=%s", code, err, out)
	}
	var result struct {
		Requests int `json:"requests"`
		Windows  []struct {
			StartMS     int64 `json:"start_ms"`
			Requests    int   `json:"requests"`
			Percentiles []struct {
				Percentile float64 `json:"percentile"`
				ValueMS    int64   `json:"value_ms"`
			} `json:"percentiles"`
		} `json:"windows"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stats output is not JSON: %v %s", err, out)
	}
	if result.Requests != 4 {
		t.Fatalf("requests: %d", result.Requests)
	}
	if len(result.Windows) != 2 {
		t.Fatalf("windows: %d %s", len(result.Windows), out)
	}
	p := func(w int) int64 {
		for _, q := range result.Windows[w].Percentiles {
			if q.Percentile == 50 {
				return q.ValueMS
			}
		}
		return 0
	}
	if p(0) != 10 || p(1) != 100 {
		t.Fatalf("per-window p50 not computed per window: %d %d %s", p(0), p(1), out)
	}
}
