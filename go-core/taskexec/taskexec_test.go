package taskexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/internal/schedule"
)

func TestParseCommandValidatesArgumentVector(t *testing.T) {
	if _, r := ParseCommand(nil, Limits{}); r != RefusalEmptyCommand {
		t.Fatalf("empty argv: %q", r)
	}
	if _, r := ParseCommand([]string{"  "}, Limits{}); r != RefusalEmptyCommand {
		t.Fatalf("blank argv[0]: %q", r)
	}
	if _, r := ParseCommand([]string{"echo", "a\x00b"}, Limits{}); r != RefusalNullByte {
		t.Fatalf("NUL: %q", r)
	}
	if _, r := ParseCommand([]string{strings.Repeat("a", CommandLimit+1)}, Limits{}); r != RefusalTooLong {
		t.Fatalf("too long: %q", r)
	}
	if _, r := ParseCommand([]string{"echo"}, Limits{TimeoutMS: 10}); r != RefusalUnsafeTimeout {
		t.Fatalf("timeout below min: %q", r)
	}
	if _, r := ParseCommand([]string{"echo"}, Limits{TimeoutMS: MaxTimeoutMS + 1}); r != RefusalUnsafeTimeout {
		t.Fatalf("timeout above max: %q", r)
	}
	if _, r := ParseCommand([]string{"echo"}, Limits{OutputCapBytes: MaxOutputCapBytes + 1}); r != RefusalUnsafeOutput {
		t.Fatalf("output cap above max: %q", r)
	}
	if _, r := ParseCommand([]string{"echo"}, Limits{OutputCapBytes: -1}); r != RefusalUnsafeOutput {
		t.Fatalf("negative output cap: %q", r)
	}
	cmd, r := ParseCommand([]string{"echo", "hi"}, Limits{})
	if r != "" || cmd.TimeoutMS != DefaultTimeoutMS || cmd.OutputCapBytes != DefaultOutputCapBytes {
		t.Fatalf("defaults not applied: %+v %q", cmd, r)
	}
	cmd, _ = ParseCommand([]string{"echo", "hi"}, Limits{TimeoutMS: 5000, OutputCapBytes: 100})
	if cmd.TimeoutMS != 5000 || cmd.OutputCapBytes != 100 {
		t.Fatalf("explicit limits lost: %+v", cmd)
	}
}

func TestClassifyOutcome(t *testing.T) {
	if got := ClassifyOutcome(nil, false, 0); got != OutcomeSucceeded {
		t.Fatalf("exit 0: %q", got)
	}
	if got := ClassifyOutcome(nil, false, 3); got != OutcomeFailed {
		t.Fatalf("exit 3: %q", got)
	}
	if got := ClassifyOutcome(nil, true, 0); got != OutcomeTimedOut {
		t.Fatalf("timeout: %q", got)
	}
	if got := ClassifyOutcome(os.ErrNotExist, false, 0); got != OutcomeStartFailed {
		t.Fatalf("start error: %q", got)
	}
	if OutcomeSucceeded.Failed() || OutcomeNotConfigured.Failed() {
		t.Fatal("success and not-configured must not count as failure")
	}
	for _, o := range []Outcome{OutcomeFailed, OutcomeTimedOut, OutcomeStartFailed} {
		if !o.Failed() {
			t.Fatalf("%q must count as failed", o)
		}
	}
	if !OutcomeTimedOut.Failed() {
		t.Fatal("timed out ran and was cut short: fails")
	}
}

func TestTruncateOutputKeepsBytesAndRuneBoundary(t *testing.T) {
	if got, cut := TruncateOutput([]byte("abc"), 10); got != "abc" || cut {
		t.Fatalf("%q %v", got, cut)
	}
	if got, cut := TruncateOutput([]byte("abc"), 3); got != "abc" || cut {
		t.Fatalf("exact cap must not cut: %q %v", got, cut)
	}
	// Multibyte rune boundary: 3-byte rune cut at 2 bytes must walk back.
	got, cut := TruncateOutput([]byte("中文字"), 4)
	if !cut || got != "中" {
		t.Fatalf("run boundary: %q %v", got, cut)
	}
	got, cut = TruncateOutput([]byte("中文字"), 100)
	if cut || got != "中文字" {
		t.Fatalf("under cap: %q %v", got, cut)
	}
}

func TestConfigRoundTripAndMissingFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFileName)
	table, err := LoadConfig(path)
	if err != nil || len(table) != 0 {
		t.Fatalf("missing config must be empty: %v %v", table, err)
	}
	if err := SaveConfig(path, map[string]Config{"t1": {Argv: []string{"echo", "hi"}, TimeoutMS: 5000}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil || len(loaded) != 1 || loaded["t1"].Argv[1] != "hi" || loaded["t1"].TimeoutMS != 5000 {
		t.Fatalf("round trip: %+v %v", loaded, err)
	}
	// Corrupt file must fail loudly.
	os.WriteFile(path, []byte("{not json"), 0o644)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("corrupt config must error")
	}
	// Unknown version must be refused.
	os.WriteFile(path, []byte(`{"version":9,"tasks":{}}`), 0o644)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("unknown version must error")
	}
}

func TestRunExecutesARealProcessAndCapturesOutput(t *testing.T) {
	cmd, r := ParseCommand([]string{"/bin/sh", "-c", "echo hello; echo world", ""}, Limits{TimeoutMS: 5000, OutputCapBytes: 4096})
	if r != "" {
		t.Fatal(r)
	}
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeSucceeded || res.ExitCode != 0 || res.StartErr != "" {
		t.Fatalf("result: %+v", res)
	}
	if !strings.Contains(res.Output, "hello") || !strings.Contains(res.Output, "world") {
		t.Fatalf("output: %q", res.Output)
	}
}

func TestRunClassifiesNonZeroExitAsFailure(t *testing.T) {
	cmd, _ := ParseCommand([]string{"/bin/sh", "-c", "exit 3", ""}, Limits{TimeoutMS: 5000})
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeFailed || res.ExitCode != 3 {
		t.Fatalf("result: %+v", res)
	}
}

func TestRunTimesOutAndReportsTimedOut(t *testing.T) {
	cmd, _ := ParseCommand([]string{"/bin/sh", "-c", "sleep 5", ""}, Limits{TimeoutMS: 200, OutputCapBytes: 1024})
	start := time.Now()
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeTimedOut || !res.TimedOut {
		t.Fatalf("result: %+v", res)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("timeout did not cut the process short: %s", time.Since(start))
	}
}

func TestRunStartFailureIsReportedNotSilent(t *testing.T) {
	cmd, _ := ParseCommand([]string{"/nonexistent/binary/xyz"}, Limits{TimeoutMS: 2000})
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeStartFailed || res.StartErr == "" {
		t.Fatalf("result: %+v", res)
	}
}

func TestRunCapsOutputAtTheByteLimit(t *testing.T) {
	cmd, _ := ParseCommand([]string{"/bin/sh", "-c", "yes x | head -c 200000", ""}, Limits{TimeoutMS: 8000, OutputCapBytes: 64})
	res := Run(context.Background(), cmd)
	if len(res.Output) > 64 {
		t.Fatalf("output exceeded the cap: %d", len(res.Output))
	}
	if !res.Truncated {
		t.Fatal("must report truncation")
	}
}

func TestExecutorWithNoCommandEntryReportsNotConfigured(t *testing.T) {
	dir := t.TempDir()
	e := NewExecutor(filepath.Join(dir, "task-commands.json"), filepath.Join(dir, "audit.jsonl"))
	if e.Enabled() {
		t.Fatal("no config file means not enabled")
	}
	if got := e.Execute("task-x", ""); got != schedule.NotConfigured {
		t.Fatalf("no entry must be NotConfigured, got %v", got)
	}
	if _, err := os.Stat(e.AuditPath); err == nil {
		t.Fatal("NotConfigured must not write an audit line")
	}
}

func TestExecutorRunsConfiguredCommandAndWritesAudit(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ConfigFileName)
	audit := filepath.Join(dir, "audit.jsonl")
	if err := SaveConfig(cfg, map[string]Config{"t1": {Argv: []string{"/bin/sh", "-c", "echo ran-task", ""}, TimeoutMS: 5000, OutputCapBytes: 4096}}); err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(cfg, audit)
	if !e.Enabled() {
		t.Fatal("config file means enabled")
	}
	if got := e.Execute("t1", ""); got != schedule.Succeeded {
		t.Fatalf("outcome: %v", got)
	}
	if got := e.Execute("t2", ""); got != schedule.NotConfigured {
		t.Fatalf("unconfigured task must not run: %v", got)
	}
	data, _ := os.ReadFile(audit)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly one audit line (configured run only): %q", string(data))
	}
	var rec AuditRecord
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.TaskID != "t1" || rec.Outcome != string(OutcomeSucceeded) || !strings.Contains(rec.Output, "ran-task") {
		t.Fatalf("audit record: %+v", rec)
	}
}

func TestExecutorFailingCommandIsFailedAndAudited(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ConfigFileName)
	audit := filepath.Join(dir, "audit.jsonl")
	SaveConfig(cfg, map[string]Config{"t1": {Argv: []string{"/bin/sh", "-c", "exit 7", ""}, TimeoutMS: 5000}})
	e := NewExecutor(cfg, audit)
	if got := e.Execute("t1", ""); got != schedule.Failed {
		t.Fatalf("outcome: %v", got)
	}
	data, _ := os.ReadFile(audit)
	var rec AuditRecord
	json.Unmarshal([]byte(strings.TrimSpace(string(data))), &rec)
	if rec.Outcome != string(OutcomeFailed) || rec.ExitCode != 7 {
		t.Fatalf("audit: %+v", rec)
	}
}

func TestExecutorRefusesCorruptConfigWithoutRunning(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ConfigFileName)
	os.WriteFile(cfg, []byte("{corrupt"), 0o644)
	e := NewExecutor(cfg, filepath.Join(dir, "audit.jsonl"))
	if got := e.Execute("anything", ""); got != schedule.Failed {
		t.Fatalf("corrupt config must be a visible failure, got %v", got)
	}
}

func TestRunStopsPolitelyFirstThenKillsAfterGrace(t *testing.T) {
	// The child traps SIGTERM, prints one line, then exits 0. If Run only
	// SIGKILLed it, the line would never appear.
	dir := t.TempDir()
	marker := filepath.Join(dir, "got-term.txt")
	script := "trap 'echo polite > \"$1\"; exit 0' TERM; while :; do sleep 0.2; done"
	cmd, refusal := ParseCommand([]string{"/bin/sh", "-c", script, "sh", marker}, Limits{TimeoutMS: 300, GraceMS: 2000, OutputCapBytes: 1024})
	if refusal != "" {
		t.Fatal(refusal)
	}
	start := time.Now()
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeTimedOut || !res.TimedOut {
		t.Fatalf("outcome: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("graceful stop took too long: %s", elapsed)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the child never received SIGTERM (polite first stop missing): %v", err)
	}
}

func TestRunKillsAStubbornProcessAfterGrace(t *testing.T) {
	// The child ignores SIGTERM; Kill must finish the job after the grace.
	cmd, _ := ParseCommand([]string{"/bin/sh", "-c", "trap '' TERM; while :; do sleep 0.2; done"}, Limits{TimeoutMS: 200, GraceMS: 300, OutputCapBytes: 1024})
	start := time.Now()
	res := Run(context.Background(), cmd)
	if res.Outcome != OutcomeTimedOut {
		t.Fatalf("outcome: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("stubborn process not killed after grace: %s", elapsed)
	}
}
