package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// TestCacheStatsCountsHitsAndAvoidedUsage pins the arithmetic: a hit counts as
// one avoided upstream call, and the usage it avoided is the usage its stored
// answer cost — read from the journal, not from a per-process counter.
func TestCacheStatsCountsHitsAndAvoidedUsage(t *testing.T) {
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	// One hit whose stored usage was recorded, one upstream call, one hit whose
	// usage was not recorded.
	writeCacheRecord(t, journal, "hit-1", "cache", ledger.StatusOK, map[string]int64{"input": 100, "output": 20})
	writeCacheRecord(t, journal, "miss-1", "up", ledger.StatusOK, map[string]int64{"input": 300})
	writeCacheRecord(t, journal, "hit-2", "cache", ledger.StatusOK, nil)

	out, code, err := captureStdout(func() int {
		return run([]string{"gateway", "cache", "stats", "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("cache stats: code=%d err=%v", code, err)
	}
	var answer struct {
		Hits         int              `json:"hits"`
		Misses       int              `json:"misses"`
		Measured     bool             `json:"measured"`
		HitRate      *float64         `json:"hit_rate"`
		AvoidedUsage map[string]int64 `json:"avoided_usage"`
		Unrecorded   int              `json:"unrecorded_hits"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Hits != 2 || answer.Misses != 1 {
		t.Fatalf("a hit is not a miss: %s", out)
	}
	if !answer.Measured || answer.HitRate == nil || *answer.HitRate < 0.66 || *answer.HitRate > 0.67 {
		t.Fatalf("hit rate over three requests: %s", out)
	}
	// Only the recorded hit contributes; the unrecorded one is counted apart.
	if answer.AvoidedUsage["input"] != 100 || answer.AvoidedUsage["output"] != 20 {
		t.Fatalf("the avoided usage must be the stored answer's: %s", out)
	}
	if answer.Unrecorded != 1 {
		t.Fatalf("an unmeasured saving must be counted separately: %s", out)
	}
}

// TestCacheStatsReportsNotMeasured pins the empty case: no records means no
// rate, not a 0% hit rate, and no avoided usage rather than zeros.
func TestCacheStatsReportsNotMeasured(t *testing.T) {
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "ledger"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, code, err := captureStdout(func() int {
		return runGatewayCache([]string{"stats", "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("cache stats: code=%d err=%v", code, err)
	}
	var answer struct {
		Measured     bool             `json:"measured"`
		HitRate      *float64         `json:"hit_rate"`
		AvoidedUsage map[string]int64 `json:"avoided_usage"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Measured || answer.HitRate != nil {
		t.Fatalf("no records must not read as a rate: %s", out)
	}
	if len(answer.AvoidedUsage) != 0 {
		t.Fatalf("nothing avoided must not print zero usage: %s", out)
	}
}

// TestCacheStatsLeavesTheStateDirectoryAlone pins the read-only rule the other
// diagnostics follow: inspecting a directory must not create it.
func TestCacheStatsLeavesTheStateDirectoryAlone(t *testing.T) {
	state := filepath.Join(t.TempDir(), "missing")
	if code := runGatewayCache([]string{"stats", "--state-dir", state}); code != 1 {
		t.Fatalf("a missing ledger is a read failure, got %d", code)
	}
	if _, err := os.Stat(filepath.Join(state, "ledger")); !os.IsNotExist(err) {
		t.Fatalf("the read created a directory: %v", err)
	}
}

// TestCacheStatsBadUsageIsMisuse keeps a wrong command line apart from a read
// failure.
func TestCacheStatsBadUsageIsMisuse(t *testing.T) {
	state := t.TempDir()
	for _, args := range [][]string{
		{},
		{"stats"},
		{"stats", "--state-dir", state, "extra"},
		{"lookup", "--state-dir", state},
	} {
		if code := runGatewayCache(args); code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
}

func writeCacheRecord(t *testing.T, journal *ledger.Ledger, id, upstream string, status ledger.Status, usage map[string]int64) {
	t.Helper()
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: upstream}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: 10, Usage: usage}); err != nil {
		t.Fatal(err)
	}
}
