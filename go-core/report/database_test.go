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
	usageLine := `{"type":"token_usage_record","timestamp":"2026-06-15T09:59:00.000Z","payload":{"response_id":"resp_one","usage":{"input_tokens":10,"output_tokens":5}}}`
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
	if timeline.Tokens != 105 || timeline.Cost != 0.5 || len(timeline.Sources) != 1 {
		t.Fatalf("want 15 JSONL tokens plus 90 database tokens: %+v", timeline)
	}
	if got := timeline.Sources[0]; got.AgentID != "dim" || !got.IsAvailable || got.Tokens != 105 || got.Cost != 0.5 {
		t.Fatalf("unexpected merged source: %+v", got)
	}
}

func TestBuildTimelineSourcesOmitsUnreadableDatabases(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	wrongSchema := filepath.Join(dir, "wrong-schema.sqlite")
	db, err := sql.Open("sqlite", wrongSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE unrelated (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(dir, "corrupt.sqlite")
	if err := os.WriteFile(corrupt, []byte("not a SQLite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path string }{
		{"missing usage table", wrongSchema},
		{"invalid database", corrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timeline := BuildTimelineSources(nil, map[string]tokens.Database{
				"dim": {Path: tc.path, Schema: "dim"},
			}, "day", now)
			if len(timeline.Sources) != 0 || timeline.Tokens != 0 || timeline.Cost != 0 {
				t.Fatalf("unreadable database must not be reported as measured zero: %+v", timeline)
			}
		})
	}
}
