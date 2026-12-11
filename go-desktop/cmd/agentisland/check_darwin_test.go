//go:build darwin && cgo

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/agents"
)

func TestCheckOrphansUsesSessionEvidenceAndProcessIdentity(t *testing.T) {
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	claude := defaultClaudeHome(home)
	roots := codexClaudeSessionRoots(codex, claude)
	if err := os.MkdirAll(filepath.Join(claude, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	samples := []processSample{
		{pid: 800, ppid: 1, name: "node", path: "/fixture/bin/node"},
		{pid: 801, ppid: 1, name: "codex", path: "/fixture/bin/codex"},
		{pid: 802, ppid: 1, name: "claude", path: "/Applications/Claude.app/Contents/MacOS/claude"},
		{pid: 803, ppid: 1, name: "claude", path: "/fixture/bin/claude", zombie: true},
		{pid: 804, ppid: 42, name: "claude", path: "/fixture/bin/claude"},
	}
	readArgs := func(pid int) []string {
		if pid != 800 {
			t.Fatalf("unexpected argument lookup for PID %d", pid)
		}
		return []string{"node", "/fixture/node_modules/@anthropic-ai/claude-code/cli.js"}
	}
	got := scanOrphans(samples, agents.BuiltinProfiles(), roots, now, readArgs)
	if len(got) != 1 || got[0].PID != 800 || got[0].ProfileID != "claude" {
		t.Fatalf("scan = %+v, want only the Claude process with observed inactivity", got)
	}
	p := filepath.Join(claude, "sessions", "fixture.jsonl")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, now, now); err != nil {
		t.Fatal(err)
	}
	if got := scanOrphans(samples, agents.BuiltinProfiles(), roots, now, readArgs); len(got) != 0 {
		t.Fatalf("scan with fresh activity = %+v, want none", got)
	}
}
