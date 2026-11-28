package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/settings"
)

func TestProcessSamplerDiscoversJSONLTokenRoots(t *testing.T) {
	home := t.TempDir()
	sampler := newProcessSampler("", home)
	for _, fixture := range []struct {
		agent string
		parts []string
	}{
		{"claude", []string{".claude", "projects"}},
		{"dim", []string{".dimcode", "v2", "data", "sessions"}},
		{"zcode", []string{".zcode", "cli", "rollout"}},
		{"workbuddy", []string{".workbuddy", "projects"}},
		{"workbuddy-ai", []string{".workbuddy-ai", "projects"}},
	} {
		want := filepath.Join(append([]string{home}, fixture.parts...)...)
		roots := sampler.tokenRoots[fixture.agent]
		if len(roots) == 0 || roots[0] != want {
			t.Fatalf("%s token root = %v, want %s", fixture.agent, roots, want)
		}
	}
	if _, ok := sampler.tokenRoots["codex"]; ok {
		t.Fatalf("codex root must require an explicit codex home")
	}
	codexHome := t.TempDir()
	withCodex := newProcessSampler(codexHome, home)
	if roots := withCodex.tokenRoots["codex"]; len(roots) != 1 || roots[0] != filepath.Join(codexHome, "sessions") {
		t.Fatalf("codex token root = %v", roots)
	}
}
func TestSamplerMergesRecordedSQLiteUsage(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".dimcode", "v2", "dimcode.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO usage_ledger VALUES (?, 'dim-model', '{\"promptTokens\":100,\"cacheReadTokens\":20,\"completionTokens\":10}', 0.5)", now.UTC().Format("2006-01-02T15:04:05.000Z")); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", home)
	process := processSample{pid: 909, start: 9, name: "DimAgent", path: "/Applications/DimAgent.app/Contents/MacOS/DimAgent"}
	state := sampler.snapshotSamples([]processSample{process}, now, settings.Default())
	var found bool
	for _, snapshot := range state.Snapshots {
		if snapshot.ID != "dim" {
			continue
		}
		found = true
		if snapshot.TokenUsage == nil || snapshot.TokenUsage.TokensTotal != 90 || snapshot.TokenUsage.CostTotal != 0.5 {
			t.Fatalf("dim usage: %+v", snapshot.TokenUsage)
		}
	}
	if !found {
		t.Fatalf("dim snapshot missing: %+v", state.Snapshots)
	}
}
