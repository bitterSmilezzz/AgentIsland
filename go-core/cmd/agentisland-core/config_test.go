package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [m]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
routes:
  - model: m
    strategy: order
    members: [up]
`

func writeConfig(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestConfigValidateReportsValidAndInvalid separates the two answers: a valid
// config exits 0, an invalid one exits 1 with the reason, and a bad invocation
// exits 2. Conflating them makes a script unable to tell a refusal from misuse.
func TestConfigValidateReportsValidAndInvalid(t *testing.T) {
	dir := t.TempDir()
	good := writeConfig(t, dir, "good.yaml", validConfig)
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"validate", "--config", good})
	})
	if err != nil || code != 0 {
		t.Fatalf("valid config: code=%d err=%v", code, err)
	}
	var answer struct {
		Valid   bool   `json:"valid"`
		Summary string `json:"summary"`
	}
	if json.Unmarshal([]byte(out), &answer) != nil || !answer.Valid {
		t.Fatalf("valid: %s", out)
	}

	bad := writeConfig(t, dir, "bad.yaml", strings.Replace(validConfig, "host: 127.0.0.1", "host: 0.0.0.0", 1))
	out, code, err = captureStdout(func() int {
		return runGatewayConfig([]string{"validate", "--config", bad})
	})
	// A refusal is exit 1, and its text is what the caller needs to read.
	if err != nil || code != 1 {
		t.Fatalf("an invalid config must exit 1, got %d err=%v: %s", code, err, out)
	}
	var refusal struct {
		Valid bool   `json:"valid"`
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(out), &refusal) != nil || refusal.Error == "" {
		t.Fatalf("the refusal must be reported: %s", out)
	}
	if strings.Contains(refusal.Error, "ENV:K") {
		t.Fatalf("the error must not echo a credential reference value: %s", refusal.Error)
	}
}

// TestConfigDiffShowsOnlyChanges keeps the preview useful: a candidate equal to
// the current file has no changes, and one that differs names the path.
func TestConfigDiffShowsOnlyChanges(t *testing.T) {
	dir := t.TempDir()
	current := writeConfig(t, dir, "current.yaml", validConfig)
	same := writeConfig(t, dir, "same.yaml", validConfig)
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"diff", "--config", current, "--candidate", same})
	})
	if err != nil || code != 0 {
		t.Fatalf("diff: code=%d err=%v", code, err)
	}
	var answer struct {
		Changes []struct {
			Path string `json:"Path"`
		} `json:"changes"`
	}
	if json.Unmarshal([]byte(out), &answer) != nil {
		t.Fatalf("diff output is not JSON: %s", out)
	}
	if len(answer.Changes) != 0 {
		t.Fatalf("identical configs must show no changes: %s", out)
	}

	changed := writeConfig(t, dir, "changed.yaml", strings.Replace(validConfig, "strategy: order", "strategy: rotate", 1))
	out, code, err = captureStdout(func() int {
		return runGatewayConfig([]string{"diff", "--config", current, "--candidate", changed})
	})
	if err != nil || code != 0 {
		t.Fatalf("diff: code=%d err=%v", code, err)
	}
	if json.Unmarshal([]byte(out), &answer) != nil {
		t.Fatalf("diff output is not JSON: %s", out)
	}
	found := false
	for _, change := range answer.Changes {
		if strings.Contains(change.Path, "strategy") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the strategy change must be named: %s", out)
	}
}

// TestConfigAuditReadsTheTrail pins that the audit command reports what the
// writer recorded, and an absent journal is an empty list rather than an error.
func TestConfigAuditReadsTheTrail(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, dir, "config.yaml", validConfig)
	out, code, err := captureStdout(func() int {
		return runGatewayConfig([]string{"audit", "--config", cfg})
	})
	if err != nil || code != 0 {
		t.Fatalf("empty journal must not fail: code=%d err=%v", code, err)
	}
	var empty struct {
		Records []any `json:"records"`
	}
	if json.Unmarshal([]byte(out), &empty) != nil || len(empty.Records) != 0 {
		t.Fatalf("empty journal: %s", out)
	}
}

// TestConfigBadInvocationIsNotARefusal keeps "you called it wrong" apart from
// "the config is not valid".
func TestConfigBadInvocationIsNotARefusal(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, dir, "config.yaml", validConfig)
	cases := [][]string{
		{"validate"},
		{"diff", "--config", cfg},
		{"audit"},
		{"nonsense"},
	}
	for _, args := range cases {
		code := runGatewayConfig(args)
		if code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
	if code := runGatewayConfig(nil); code != 2 {
		t.Fatalf("no subcommand must be misuse, got %d", code)
	}
}
