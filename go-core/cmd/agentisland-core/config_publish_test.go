package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/gatewaylock"
)

// TestConfigPublishPreviewsWithoutWriting pins the default: the command answers
// with the diff and leaves the file byte for byte as it was. A preview that
// wrote would make the dry run indistinguishable from the change.
func TestConfigPublishPreviewsWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	before, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate})
	})
	if err != nil || code != 0 {
		t.Fatalf("preview: code=%d err=%v out=%s", code, err, out)
	}
	var answer struct {
		Applied bool `json:"applied"`
		Changes []struct {
			Path string `json:"Path"`
		} `json:"changes"`
	}
	if json.Unmarshal([]byte(out), &answer) != nil {
		t.Fatalf("preview output is not JSON: %s", out)
	}
	if answer.Applied {
		t.Fatalf("a preview must not claim to have applied anything: %s", out)
	}
	if len(answer.Changes) == 0 {
		t.Fatalf("the preview must name the change: %s", out)
	}
	after, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("the preview rewrote the config file")
	}
}

// TestConfigPublishAppliesWithExplicitFlag pins the write path: --apply writes
// the candidate, and the answer says it was applied rather than only previewed.
func TestConfigPublishAppliesWithExplicitFlag(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply", "--actor", "tester", "--reason", "exercise the write path"})
	})
	if err != nil || code != 0 {
		t.Fatalf("apply: code=%d err=%v out=%s", code, err, out)
	}
	var answer struct {
		Applied bool `json:"applied"`
	}
	if json.Unmarshal([]byte(out), &answer) != nil || !answer.Applied {
		t.Fatalf("apply must report that it applied: %s", out)
	}
	stored, err := config.Load(current)
	if err != nil {
		t.Fatalf("the published file must load: %v", err)
	}
	if len(stored.Routes) == 0 || string(stored.Routes[0].Strategy) != "rotate" {
		t.Fatalf("the candidate was not published: %+v", stored.Routes)
	}
}

// TestConfigPublishRecordsWhatItChanged pins the trail: an applied change leaves
// an audit record naming who and why, and a preview leaves none.
func TestConfigPublishRecordsWhatItChanged(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	if _, code, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate})
	}); code != 0 {
		t.Fatalf("preview code: %d", code)
	}
	records, err := config.ReadAudit(config.AuditPathFor(current))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("a preview must not write an audit record: %+v", records)
	}
	if _, code, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply", "--actor", "tester", "--reason", "why not"})
	}); code != 0 {
		t.Fatalf("apply code: %d", code)
	}
	records, err = config.ReadAudit(config.AuditPathFor(current))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("an applied change must leave one record: %+v", records)
	}
	if records[0].Actor != "tester" || records[0].Reason != "why not" {
		t.Fatalf("the record must name who and why: %+v", records[0])
	}
	if len(records[0].Diff) == 0 {
		t.Fatalf("the record must carry the diff: %+v", records[0])
	}
}

// TestConfigPublishRefusesAnInvalidCandidate pins that a rejected candidate never
// reaches the disk: the file keeps its bytes and the exit code is 1, not 2.
func TestConfigPublishRefusesAnInvalidCandidate(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	bad := writeConfig(t, dir, "bad.yaml", strings.Replace(validConfig, "host: 127.0.0.1", "host: 0.0.0.0", 1))
	before, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, code, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", bad, "--apply"})
	}); code != 1 {
		t.Fatalf("an invalid candidate must exit 1, got %d", code)
	}
	after, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("a refused candidate was written anyway")
	}
}

// TestConfigPublishRefusesWhileAnotherWriterHoldsTheLock pins the reason the lock
// exists: a second writer must be refused by name instead of racing.
func TestConfigPublishRefusesWhileAnotherWriterHoldsTheLock(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	held, err := gatewaylock.Acquire(current + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	before, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, code, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
	}); code != 1 {
		t.Fatalf("a held lock must refuse the write, got %d", code)
	}
	after, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("the write went through despite the held lock")
	}
}

// TestConfigPublishBadInvocationIsMisuse keeps a wrong call (2) apart from a
// refused candidate (1).
func TestConfigPublishBadInvocationIsMisuse(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, dir, "config.yaml", validConfig)
	for _, args := range [][]string{
		{"publish"},
		{"publish", "--config", cfg},
		{"publish", "--candidate", cfg},
		{"publish", "--config", cfg, "--candidate", cfg, "extra"},
	} {
		if code := runGatewayConfig(args); code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
}

// Each audit record names the exact bytes replaced by its publish. Once a
// backup expires, its audit name must stay expired through later publishes.
func TestConfigPublishCanApplyMoreThanOnce(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "gateway.yaml", validConfig)
	const retained = 20
	const count = retained + 4
	var before [][]byte
	for i := range count {
		data, err := os.ReadFile(current)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, data)
		strategy := []string{"rotate", "usage"}[i%2]
		candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: "+strategy, 1))
		out, code, err := captureStdout(func() int {
			return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
		})
		if err != nil || code != 0 {
			t.Fatalf("apply %d failed: code=%d err=%v out=%s", i+1, code, err, out)
		}
	}
	records, err := config.ReadAudit(config.AuditPathFor(current))
	if err != nil || len(records) != count {
		t.Fatalf("expected one record per publish: count=%d, err=%v", len(records), err)
	}
	seen := map[string]bool{}
	for i, record := range records {
		name := record.Backup
		if name == "" || name != filepath.Base(name) || seen[name] {
			t.Fatalf("audit record %d lacks a distinct backup basename", i+1)
		}
		seen[name] = true
		data, err := os.ReadFile(filepath.Join(dir, name))
		if i < count-retained {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expired backup %d is still present or unreadable: %v", i+1, err)
			}
		} else if err != nil || !bytes.Equal(data, before[i]) {
			t.Fatalf("audit record %d does not refer to the exact previous bytes: %v", i+1, err)
		}
	}
}

func TestConfigPublishOutlivesItsOwnBackups(t *testing.T) {
	dir := t.TempDir()
	const legacy = "previous backup bytes"
	fixed := writeConfig(t, dir, "config.backup", legacy)
	for n := 1; n <= 1000; n++ {
		writeConfig(t, dir, "config.backup."+strconv.Itoa(n), legacy)
	}
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
	})
	if err != nil || code != 0 {
		t.Fatalf("publish with legacy backups: code=%d err=%v out=%s", code, err, out)
	}
	for _, path := range []string{fixed, filepath.Join(dir, "config.backup.1"), filepath.Join(dir, "config.backup.1000")} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != legacy {
			t.Fatalf("legacy backup %s changed: %v", filepath.Base(path), err)
		}
	}
}

func TestConfigPublishSeesBillingOnlyChanges(t *testing.T) {
	for _, c := range []struct {
		name   string
		before string
		after  string
		path   string
	}{
		{
			name:   "token project",
			before: validConfig,
			after:  strings.Replace(validConfig, "    allow_models: [\"*\"]", "    allow_models: [\"*\"]\n    project: alpha", 1),
			path:   "tokens[0].project",
		},
		{
			name:   "token budget",
			before: validConfig,
			after:  strings.Replace(validConfig, "    allow_models: [\"*\"]", "    allow_models: [\"*\"]\n    budget: 5000", 1),
			path:   "tokens[0].budget",
		},
		{
			name:   "price table",
			before: validConfig,
			after:  validConfig + "currency: USD\nprices:\n  - model: m\n    input_per_m: 100\n",
			path:   "prices[0].input_per_m",
		},
		{
			name:   "price history",
			before: validConfig,
			after:  validConfig + "price_history:\n  - effective_at_ms: 1000\n    prices:\n      - model: m\n        input_per_m: 50\n",
			path:   "price_history[0].effective_at_ms",
		},
		{
			name:   "cache block",
			before: validConfig,
			after:  validConfig + "cache:\n  enabled: true\n  max_entries: 8\n",
			path:   "cache.enabled",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			current := writeConfig(t, dir, "config.yaml", c.before)
			candidate := writeConfig(t, dir, "next.yaml", c.after)
			out, code, err := captureStdout(func() int {
				return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate})
			})
			if err != nil || code != 0 {
				t.Fatalf("preview: code=%d err=%v out=%s", code, err, out)
			}
			var answer struct {
				Changes []struct {
					Path string `json:"Path"`
				} `json:"changes"`
			}
			if json.Unmarshal([]byte(out), &answer) != nil {
				t.Fatalf("preview output is not JSON: %s", out)
			}
			found := false
			for _, change := range answer.Changes {
				if change.Path == c.path {
					found = true
				}
			}
			if !found {
				t.Fatalf("the preview must name %s: %s", c.path, out)
			}
			// The same change must leave exactly one record when applied.
			if _, code, _ := captureStdout(func() int {
				return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply", "--actor", "tester"})
			}); code != 0 {
				t.Fatalf("apply code: %d", code)
			}
			records, err := config.ReadAudit(config.AuditPathFor(current))
			if err != nil {
				t.Fatal(err)
			}
			if len(records) != 1 {
				t.Fatalf("a billing change must leave one record: %+v", records)
			}
			if len(records[0].Diff) == 0 {
				t.Fatalf("the record must carry the diff: %+v", records[0])
			}
		})
	}
}

// TestConfigPublishStatesTheRuntimeScope pins the honesty of the answer: a
// publish writes the file and says so, but it must not imply that an already
// running gateway picked the new configuration up. The gateway reads its
// configuration once at startup and has no reload path, so claiming more
// would make "applied" mean two different things in two commands.
func TestConfigPublishStatesTheRuntimeScope(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
	})
	if err != nil || code != 0 {
		t.Fatalf("apply: code=%d err=%v out=%s", code, err, out)
	}
	var answer struct {
		Applied bool   `json:"applied"`
		RunTime string `json:"runtime"`
	}
	if json.Unmarshal([]byte(out), &answer) != nil || !answer.Applied {
		t.Fatalf("apply must report that it applied: %s", out)
	}
	// Both effects must be named. serve handles SIGHUP since the reload work,
	// so an answer that only says "restart" sends the operator into downtime it
	// does not need; an answer that only says "SIGHUP" would claim a routing
	// change takes effect without a restart, which ApplyConfig refuses.
	for _, want := range []string{"SIGHUP", "restart"} {
		if !strings.Contains(answer.RunTime, want) {
			t.Fatalf("the answer must name %q: %q", want, answer.RunTime)
		}
	}
	// A preview never claims a runtime effect at all.
	preview, _, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate})
	})
	var seen struct {
		RunTime string `json:"runtime"`
	}
	if json.Unmarshal([]byte(preview), &seen) != nil || seen.RunTime != "" {
		t.Fatalf("a preview must not describe a runtime effect: %s", preview)
	}
}
