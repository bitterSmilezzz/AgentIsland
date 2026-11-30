package main

import (
	"encoding/json"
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

// TestConfigPublishCanApplyMoreThanOnce pins the defect that made the write
// command usable exactly once: every publish keeps a backup, and the first
// version refused when config.backup already existed. A write path that works
// once is not a write path.
func TestConfigPublishCanApplyMoreThanOnce(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "config.yaml", validConfig)
	strategies := []string{"rotate", "usage"}
	for i, strategy := range strategies {
		candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: "+strategy, 1))
		out, code, err := captureStdout(func() int {
			return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
		})
		if err != nil || code != 0 {
			t.Fatalf("apply %d failed: code=%d err=%v out=%s", i+1, code, err, out)
		}
	}
	// Every generation is kept: the earlier bytes are still on disk under
	// their own name rather than overwritten by the second publish.
	for _, name := range []string{"config.backup", "config.backup.1"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s must survive: %v", name, err)
		}
	}
	// The audit trail names the backup this change protected, and there are
	// two records because two changes were applied.
	records, err := config.ReadAudit(config.AuditPathFor(current))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("two applied changes, two records: %+v", records)
	}
	if records[1].Backup == "" || records[1].Backup == records[0].Backup {
		t.Fatalf("the second record must name its own backup: %+v", records)
	}
}

// TestConfigPublishOutlivesItsOwnBackups pins the second form of the same
// defect: archived generations must not accumulate without bound. Before the
// retention window, a directory holding every name from .1 upward made every
// further publish fail with "no free backup name" — the write path became
// permanently unusable, and it took a thousand publishes to get there, so no
// short test would ever have seen it.
func TestConfigPublishOutlivesItsOwnBackups(t *testing.T) {
	dir := t.TempDir()
	// Occupy every name an earlier build could have written, well past the
	// retained window.
	for n := 1; n <= 1000; n++ {
		name := filepath.Join(dir, "config.backup."+strconv.Itoa(n))
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	current := writeConfig(t, dir, "config.yaml", validConfig)
	candidate := writeConfig(t, dir, "next.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	// The old fixed name is present too, as an earlier publish leaves it.
	if err := os.WriteFile(filepath.Join(dir, "config.backup"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, code, _ := captureStdout(func() int {
		return runGatewayConfig([]string{"publish", "--config", current, "--candidate", candidate, "--apply"})
	})
	if code != 0 {
		t.Fatalf("publish must survive a full set of archived names, got %d", code)
	}
	// The retained window is bounded: the oldest generations are gone.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	kept := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "config.backup.") {
			kept++
		}
	}
	// The bound is enforced before the rename, so one extra generation can
	// exist between pruning and archiving. "Bounded" is the promise; "exactly
	// N" is not.
	if kept > config.MaxBackupGenerations+1 {
		t.Fatalf("archived generations were not pruned: %d kept", kept)
	}
	if kept == 0 {
		t.Fatal("pruning removed everything, including the newest generation")
	}
}

// TestConfigPublishSeesBillingOnlyChanges pins the regression this fixed:
// the preview used to omit every token field except id/hash/allow_models, and
// every price field. A change that touched only a project, a budget or a
// price therefore produced an empty diff, so Publish applied it and the audit
// dropped the record — the trail said nothing happened.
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
			after:  validConfig + "prices:\n  - model: m\n    input_per_m: 100\n",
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
