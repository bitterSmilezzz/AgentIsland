package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/alertstate"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/remote"
	"agentisland.local/core/render"
	"agentisland.local/core/settings"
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

// TestAlertCheckIgnoresCacheHitsForLatencyRule pins that a cached answer cannot
// make a slow upstream look fast.
//
// The rule watches p95 over the window. A cache hit carries 0ms because nothing
// was measured; counting it drags the percentile down exactly under heavy cache
// traffic, which is when the upstream is busiest and the alert matters most.
func TestAlertCheckIgnoresCacheHitsForLatencyRule(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1_800_000_000_000)
	write := func(upstream string, duration int64, suffix string) {
		id := ledger.NewID("alert-latency", upstream, suffix)
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: now - 1000, Token: "local", Model: "m", Upstream: upstream}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: duration}); err != nil {
			t.Fatal(err)
		}
	}
	write("up", 900, "a")
	write("up", 900, "b")
	for i := 0; i < 100; i++ {
		write(gateway.CacheUpstreamSentinel, 0, fmt.Sprint(i))
	}
	out, code, err := captureStdout(func() int {
		return runGatewayAlert([]string{"check", "--state-dir", state,
			"--rule", "p95_ms:above:500", "--now", fmt.Sprint(now)})
	})
	if err != nil || code != 0 {
		t.Fatalf("alert check: code=%d err=%v out=%s", code, err, out)
	}
	var answer alertAnswer
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatalf("not JSON: %v %s", err, out)
	}
	if !answer.Fired {
		t.Fatalf("a 900ms upstream p95 must fire above 500: %s", out)
	}
	if answer.Value == nil || *answer.Value != 900 {
		t.Fatalf("the rule must read the upstream latency: %s", out)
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

// TestAlertFireSendsThroughNotifierAndConsumesWindow pins the delivery path: a
// firing rule goes out through the notification subsystem, and the window is
// remembered so a second run of the same window stays quiet.
func TestAlertFireSendsThroughNotifierAndConsumesWindow(t *testing.T) {
	// A user who turned sending on: the switches are theirs, so the fixture
	// states them instead of inheriting a default nobody chose.
	policy := settings.Default().RemotePolicy
	policy.MasterEnabled = true
	state, settingsDir, received := alertFireFixture(t, policy, "customHTTP")
	args := []string{"fire", "--state-dir", state, "--settings-dir", settingsDir,
		"--rule", "error_rate:above:0.4", "--channel", "customHTTP", "--now", "180000", "--window-ms", "60000"}
	out, code, err := captureStdout(func() int { return runGatewayAlert(args) })
	if err != nil || code != 0 {
		t.Fatalf("fire: code=%d err=%v", code, err)
	}
	var answer struct {
		Delivered bool   `json:"delivered"`
		Attempted bool   `json:"attempted"`
		Delivery  string `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.Attempted || !answer.Delivered || answer.Delivery != "平台已受理" {
		t.Fatalf("the send must be attempted and accepted: %s", out)
	}
	if got := received(); len(got) != 1 {
		t.Fatalf("exactly one request must reach the channel, got %d", len(got))
	}
	// The same window again: quiet, and nothing else leaves the machine.
	out, code, err = captureStdout(func() int { return runGatewayAlert(args) })
	if err != nil || code != 0 {
		t.Fatalf("second fire: code=%d err=%v", code, err)
	}
	var again struct {
		Delivered bool   `json:"delivered"`
		Attempted bool   `json:"attempted"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(out), &again); err != nil {
		t.Fatal(err)
	}
	if again.Attempted || again.Delivered || again.Reason == "" {
		t.Fatalf("a reported window must not be sent twice: %s", out)
	}
	if got := received(); len(got) != 1 {
		t.Fatalf("no second request may reach the channel, got %d", len(got))
	}
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	writeAlertSample(t, journal, 240_001, ledger.StatusFailed)
	out, code, err = captureStdout(func() int {
		return runGatewayAlert([]string{"fire", "--state-dir", state, "--settings-dir", settingsDir,
			"--rule", "error_rate:above:0.4", "--channel", "customHTTP", "--now", "240001", "--window-ms", "60000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("next window: code=%d err=%v", code, err)
	}
	var later struct {
		Delivered bool `json:"delivered"`
	}
	if err := json.Unmarshal([]byte(out), &later); err != nil || !later.Delivered {
		t.Fatalf("a later window is a new event: %s, %v", out, err)
	}
	if got := received(); len(got) != 2 {
		t.Fatalf("the next window reports once more, got %d", len(got))
	}
}

// TestAlertFireKeepsTheWindowAfterAFailedSend pins the one case a failed send
// must not consume: swallowing it would lose the alert rather than delay it.
func TestAlertFireKeepsTheWindowAfterAFailedSend(t *testing.T) {
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	writeAlertSample(t, journal, 180_000, ledger.StatusFailed)
	settingsDir := t.TempDir()
	writeSettings(t, settingsDir, map[string]any{
		"remote_kind": "customHTTP",
		"remote_policy": map[string]any{
			"master_enabled":   true,
			"send_failure":     true,
			"throttle_seconds": 1,
		},
		"remote_channels": map[string]any{
			"customHTTP": map[string]any{"urlTemplate": "http://127.0.0.1:1/send", "bodyTemplate": "title={title}&desp={body}"},
		},
	})
	out, code, err := captureStdout(func() int {
		return runGatewayAlert([]string{"fire", "--state-dir", state, "--settings-dir", settingsDir,
			"--rule", "error_rate:above:0.4", "--channel", "customHTTP", "--now", "180000", "--window-ms", "60000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("fire: code=%d err=%v", code, err)
	}
	var answer struct {
		Delivered bool   `json:"delivered"`
		Delivery  string `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Delivered {
		t.Fatalf("a failed send must not claim delivery: %s", out)
	}
	remembered, err := alertstate.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	if remembered.Has("error_rate:above:0.4", 180000) {
		t.Fatal("a failed send must leave the window open for the next run")
	}
}

// TestAlertFireRecordsAGatedWindow pins that a policy decline closes the
// window: retrying it would route around the user's own switch.
func TestAlertFireRecordsAGatedWindow(t *testing.T) {
	policy := settings.Default().RemotePolicy
	policy.MasterEnabled = false
	state, settingsDir, received := alertFireFixture(t, policy, "customHTTP")
	out, code, err := captureStdout(func() int {
		return runGatewayAlert([]string{"fire", "--state-dir", state, "--settings-dir", settingsDir,
			"--rule", "error_rate:above:0.4", "--channel", "customHTTP", "--now", "180000", "--window-ms", "60000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("fire: code=%d err=%v", code, err)
	}
	var answer struct {
		Delivered bool   `json:"delivered"`
		Attempted bool   `json:"attempted"`
		Delivery  string `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.Attempted || answer.Delivered || answer.Delivery != "未发：总开关未开" {
		t.Fatalf("the gate must be reported as a decline, not a delivery: %s", out)
	}
	if got := received(); len(got) != 0 {
		t.Fatalf("a closed master switch must keep every request home, got %d", len(got))
	}
	remembered, err := alertstate.Load(state)
	if err != nil || !remembered.Has("error_rate:above:0.4", 180000) {
		t.Fatalf("a declined window must be remembered: %v, %v", remembered, err)
	}
}

// TestAlertFireWithoutSettingsOnlyDecides keeps the preview honest: without a
// settings directory there is nothing to send through, so it must not pretend.
func TestAlertFireWithoutSettingsOnlyDecides(t *testing.T) {
	// A user who turned sending on: the switches are theirs, so the fixture
	// states them instead of inheriting a default nobody chose.
	policy := settings.Default().RemotePolicy
	policy.MasterEnabled = true
	state, _, received := alertFireFixture(t, policy, "customHTTP")
	out, code, err := captureStdout(func() int {
		return runGatewayAlert([]string{"fire", "--state-dir", state, "--rule", "error_rate:above:0.4", "--now", "180000", "--window-ms", "60000"})
	})
	if err != nil || code != 0 {
		t.Fatalf("fire: code=%d err=%v", code, err)
	}
	var answer struct {
		Delivered bool `json:"delivered"`
		Attempted bool `json:"attempted"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Attempted || answer.Delivered {
		t.Fatalf("without settings nothing is sent: %s", out)
	}
	if got := received(); len(got) != 0 {
		t.Fatalf("no request may leave without settings, got %d", len(got))
	}
}

// alertFireFixture builds a state dir with a firing ledger window and a
// loopback channel that records what actually arrives.
func alertFireFixture(t *testing.T, policy settings.Policy, channel string) (string, string, func() []string) {
	t.Helper()
	state := t.TempDir()
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	writeAlertSample(t, journal, 150_001, ledger.StatusOK)
	writeAlertSample(t, journal, 180_000, ledger.StatusFailed)

	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	// The fixture states the policy it was given. The stock default has the
	// master switch off, so relying on it would test a configuration the caller
	// never asked for.
	settingsDir := t.TempDir()
	writeSettings(t, settingsDir, map[string]any{
		"remote_kind": channel,
		"remote_policy": map[string]any{
			"master_enabled":    policy.MasterEnabled,
			"send_failure":      policy.SendFailure,
			"send_cost_spike":   policy.SendCostSpike,
			"throttle_seconds":  1,
			"away_idle_seconds": 120,
			"only_when_away":    false,
		},
		"remote_channels": map[string]any{
			channel: map[string]any{"urlTemplate": server.URL + "/send", "bodyTemplate": "title={title}&desp={body}"},
		},
	})
	return state, settingsDir, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, len(bodies))
		copy(out, bodies)
		return out
	}
}

// writeSettings writes the subset of settings.json the alert command reads.
func writeSettings(t *testing.T, dir string, payload map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAlertFireDoesNotResendAnUnconfirmedWindow(t *testing.T) {
	stateDir, settingsDir := t.TempDir(), t.TempDir()
	threshold, err := gateway.ParseThreshold("error_rate:above:0.4")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	dispatch := func(render.Inputs, settings.Policy, remote.Channel, settings.ChannelConfig, remote.Presence) remote.Result {
		calls++
		return remote.Result{Kind: remote.ResultUnconfirmed, Text: "SMTP 未确认受理"}
	}
	out := alertAnswer{EventKind: render.EventFailure}
	if code := fireAlert(&out, threshold, stateDir, settingsDir, "smtpEmail", "away", 180000, 180000, dispatch); code != 0 {
		t.Fatalf("first fire exited %d", code)
	}
	if out.Delivered || !out.Attempted || out.DeliveryStatus != remote.ResultUnconfirmed {
		t.Fatalf("unconfirmed receipt was lost: %+v", out)
	}
	out = alertAnswer{EventKind: render.EventFailure}
	if code := fireAlert(&out, threshold, stateDir, settingsDir, "smtpEmail", "away", 180001, 180000, dispatch); code != 0 {
		t.Fatalf("second fire exited %d", code)
	}
	if calls != 1 || out.Attempted {
		t.Fatalf("same alert window was resubmitted: dispatches=%d", calls)
	}
	out = alertAnswer{EventKind: render.EventFailure}
	if code := fireAlert(&out, threshold, stateDir, settingsDir, "smtpEmail", "away", 240000, 240000, dispatch); code != 0 || calls != 2 {
		t.Fatalf("a later alert window must be eligible: dispatches=%d, exit=%d", calls, code)
	}
}
