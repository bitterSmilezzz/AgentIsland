package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"agentisland.local/core/gateway/ledger"
)

func TestAlertCheckReportsWhatWouldBeSent(t *testing.T) {
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		at     int64
		status ledger.Status
	}{
		{120_000, ledger.StatusOK}, // Lower bound excluded.
		{120_001, ledger.StatusOK},
		{180_000, ledger.StatusFailed}, // Upper bound included.
		{180_001, ledger.StatusOK},     // Future entry excluded.
	} {
		writeAlertSample(t, journal, sample.at, sample.status)
	}
	out, code, err := captureStdout(func() int {
		return run([]string{"gateway", "alert", "check", "--state-dir", state, "--rule", "error_rate:above:0.4", "--now", "180000", "--window-ms", "60000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("alert: code=%d err=%v", code, err)
	}
	var answer struct {
		Fired     bool    `json:"fired"`
		EventKind string  `json:"event_kind"`
		Message   string  `json:"message"`
		DedupKey  string  `json:"dedup_key"`
		Delivered *bool   `json:"delivered"`
		Value     float64 `json:"value"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.Fired || answer.Value != 0.5 {
		t.Fatalf("only the two in-window requests must be evaluated: %s", out)
	}
	if answer.EventKind != "failure" || answer.Message != "gateway error_rate: 0.50 (limit 0.40)" {
		t.Fatalf("unexpected preview: %s", out)
	}
	if answer.Delivered == nil || *answer.Delivered {
		t.Fatalf("the preview must explicitly report delivered=false: %s", out)
	}
	if answer.DedupKey != "error_rate:above:0.4|60000|180000" {
		t.Fatalf("unexpected window key: %s", out)
	}
}

func TestAlertCheckDefaultsToCurrentTime(t *testing.T) {
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	writeAlertSample(t, journal, time.Now().UnixMilli(), ledger.StatusFailed)
	out, code, err := captureStdout(func() int {
		return runGatewayAlert([]string{"check", "--state-dir", state, "--rule", "error_rate:above:0.4"})
	})
	if err != nil || code != 0 {
		t.Fatalf("alert: code=%d err=%v", code, err)
	}
	var answer struct {
		Fired bool `json:"fired"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil || !answer.Fired {
		t.Fatalf("the default lookback must include a new request: %s, %v", out, err)
	}
}

func TestAlertCheckDistinguishesNoSampleFromZero(t *testing.T) {
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, measured := range []bool{false, true} {
		if measured {
			writeAlertSample(t, journal, 1, ledger.StatusOK)
		}
		out, code, err := captureStdout(func() int {
			return runGatewayAlert([]string{"check", "--state-dir", state, "--rule", "error_rate:above:0.4", "--now", "1"})
		})
		if err != nil || code != 0 {
			t.Fatalf("alert: code=%d err=%v", code, err)
		}
		var answer struct {
			Fired     bool     `json:"fired"`
			Reason    string   `json:"reason"`
			EventKind string   `json:"event_kind"`
			Value     *float64 `json:"value"`
		}
		if err := json.Unmarshal([]byte(out), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Fired || answer.EventKind != "" {
			t.Fatalf("quiet rule must have no carrier: %s", out)
		}
		if measured && (answer.Value == nil || *answer.Value != 0) {
			t.Fatalf("measured zero must be present: %s", out)
		}
		if !measured && (answer.Value != nil || answer.Reason != "no requests") {
			t.Fatalf("missing sample must omit value and explain why: %s", out)
		}
	}
}

func TestAlertCheckLeavesLedgerUnchanged(t *testing.T) {
	state := t.TempDir()
	args := []string{"check", "--state-dir", state, "--rule", "error_rate:above:0.4"}
	dir := filepath.Join(state, "ledger")
	if code := runGatewayAlert(args); code != 1 {
		t.Fatalf("missing ledger must be a read failure, got %d", code)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read created a missing ledger directory: %v", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ledger-000001.jsonl")
	const futureRecord = `{"v":999,"id":"future"}` + "\n"
	if err := os.WriteFile(path, []byte(futureRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runGatewayAlert(args); code != 1 {
		t.Fatalf("future schema must be a read failure, got %d", code)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != futureRecord {
		t.Fatalf("future journal changed after read: %s, %v", data, err)
	}
	// A read must not add a quarantine directory either: the journal is the
	// record, and copying it aside looks like a repair that never happened.
	names, err := os.ReadDir(dir)
	if err != nil || len(names) != 1 || names[0].Name() != "ledger-000001.jsonl" {
		t.Fatalf("read left entries behind: %v, %v", names, err)
	}
}

func TestAlertCheckBadRuleIsMisuse(t *testing.T) {
	state := t.TempDir()
	cases := [][]string{
		{},
		{"check"},
		{"check", "--state-dir", state},
		{"check", "--state-dir", state, "--rule", "error_rate"},
		{"check", "--state-dir", state, "--rule", "bogus:above:1"},
		{"check", "--state-dir", state, "--rule", "error_rate:above:0.4", "--window-ms", "0"},
		{"check", "--state-dir", state, "--rule", "error_rate:above:0.4", "--now", "-1"},
		{"apply", "--state-dir", state, "--rule", "error_rate:above:1"},
	}
	for _, args := range cases {
		if code := runGatewayAlert(args); code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
}

func writeAlertSample(t *testing.T, journal *ledger.Ledger, at int64, status ledger.Status) {
	t.Helper()
	id := ledger.NewID("alert", strconv.FormatInt(at, 10))
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: at, Token: "local", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: 10}); err != nil {
		t.Fatal(err)
	}
}
