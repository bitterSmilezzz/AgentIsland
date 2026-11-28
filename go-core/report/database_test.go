package report

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/tokens"
)

func TestBuildTimelineSourcesIncludesDatabaseUsage(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "dim.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	nowISO := now.Format("2006-01-02T15:04:05.000Z")
	if _, err := db.Exec("INSERT INTO usage_ledger VALUES (?, 'dim-model', '{\"promptTokens\":100,\"cacheReadTokens\":20,\"completionTokens\":10}', 0.5)", nowISO); err != nil {
		t.Fatal(err)
	}
	databases := map[string]tokens.Database{"dim": {Path: path, Schema: "dim"}}
	for _, rangeValue := range []string{"day", "week", "month"} {
		timeline := BuildTimelineSources(nil, databases, rangeValue, now)
		if timeline.Tokens != 90 || timeline.Cost != 0.5 {
			t.Fatalf("%s timeline: %+v", rangeValue, timeline)
		}
		if len(timeline.Sources) != 1 || timeline.Sources[0].AgentID != "dim" || !timeline.Sources[0].IsAvailable {
			t.Fatalf("%s sources: %+v", rangeValue, timeline.Sources)
		}
	}
}

func TestBuildTimelineSourcesSkipsMissingDatabaseAndKeepsAvailableZero(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	timeline := BuildTimelineSources(nil, map[string]tokens.Database{"dim": {Path: filepath.Join(t.TempDir(), "missing.sqlite"), Schema: "dim"}}, "day", now)
	if timeline.Tokens != 0 || len(timeline.Sources) != 0 {
		t.Fatalf("missing database: %+v", timeline)
	}
	empty := filepath.Join(t.TempDir(), "empty.sqlite")
	db, err := sql.Open("sqlite", empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	timeline = BuildTimelineSources(nil, map[string]tokens.Database{"dim": {Path: empty, Schema: "dim"}}, "day", now)
	if len(timeline.Sources) != 1 || !timeline.Sources[0].IsAvailable || timeline.Sources[0].Tokens != 0 {
		t.Fatalf("available empty database: %+v", timeline.Sources)
	}
}

func TestBuildTimelineSourcesMergesJSONLAndDatabase(t *testing.T) {
	root := t.TempDir()
	usageLine := "{\"timestamp\":\"2026-06-15T09:59:00.000Z\",\"id\":\"one\",\"model\":\"m\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}"
	if err := os.WriteFile(filepath.Join(root, "usage.jsonl"), []byte(usageLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "dim.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO usage_ledger VALUES (?, 'dim-model', '{\"promptTokens\":100,\"cacheReadTokens\":20,\"completionTokens\":10}', 0.5)", now.Format("2006-01-02T15:04:05.000Z")); err != nil {
		t.Fatal(err)
	}
	timeline := BuildTimelineSources(map[string][]string{"dim": {root}}, map[string]tokens.Database{"dim": {Path: path, Schema: "dim"}}, "day", now)
	if len(timeline.Sources) != 1 || timeline.Sources[0].AgentID != "dim" || timeline.Tokens != 90 {
		t.Fatalf("database was not used: %+v", timeline)
	}
}
