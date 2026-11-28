package tokens

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func tokenDatabase(t *testing.T, ddl ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range ddl {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestScanDatabaseRecordedUsage(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	nowISO := time.UnixMilli(now).UTC().Format("2006-01-02T15:04:05.000Z")
	for _, fixture := range []struct {
		name, schema, ddl, insert, model string
		tokens                           int64
		cost                             float64
	}{
		{
			"dim", "dim",
			"CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)",
			"INSERT INTO usage_ledger VALUES ('" + nowISO + "', 'dim-model', '{\"promptTokens\":100,\"cacheReadTokens\":20,\"completionTokens\":10}', 0.5)",
			"dim-model", 90, 0.5,
		},
		{
			"minimax", "minimax",
			"CREATE TABLE local_runtime_token_usage (ts INTEGER, model TEXT, input_tokens INTEGER, cache_write_tokens INTEGER, output_tokens INTEGER, reasoning_tokens INTEGER, cost_usd REAL)",
			"INSERT INTO local_runtime_token_usage VALUES (" + "1781517600000" + ", 'minimax-model', 100, 20, 10, 5, 0.1)",
			"minimax-model", 135, 0.1,
		},
		{
			"opencode", "opencode",
			"CREATE TABLE message (time_created INTEGER, data TEXT)",
			"INSERT INTO message VALUES (" + "1781517600000" + ", '{\"role\":\"assistant\",\"modelID\":\"oc-model\",\"tokens\":{\"input\":100,\"output\":10,\"reasoning\":5,\"cache\":{\"write\":2}},\"cost\":0.2}')",
			"oc-model", 117, 0.2,
		},
		{
			"zcode", "zcode",
			"CREATE TABLE message (time_created INTEGER, data TEXT)",
			"INSERT INTO message VALUES (" + "1781517600000" + ", '{\"role\":\"assistant\",\"modelID\":\"zc-model\",\"tokens\":{\"input\":100,\"output\":10,\"cache\":{\"read\":20}},\"cost\":0.3}')",
			"zc-model", 90, 0.3,
		},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			path := tokenDatabase(t, fixture.ddl)
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(fixture.insert); err != nil {
				t.Fatal(err)
			}
			report := ScanDatabase(path, fixture.schema, now)
			if report.Tokens24h != fixture.tokens || report.TokensTotal != fixture.tokens {
				t.Fatalf("tokens: %+v, want %d", report, fixture.tokens)
			}
			if report.Cost24h != fixture.cost || report.CostTotal != fixture.cost || report.CostEstimated {
				t.Fatalf("cost: %+v, want recorded %.2f", report, fixture.cost)
			}
			model := report.Models[fixture.model]
			if model.Tokens != fixture.tokens || model.Cost != fixture.cost {
				t.Fatalf("model: %+v", model)
			}
		})
	}
}

func TestScanDatabaseIgnoresMissingAndUnknownSources(t *testing.T) {
	if report := ScanDatabase(filepath.Join(t.TempDir(), "missing.sqlite"), "dim", 1); report.TokensTotal != 0 || len(report.Models) != 0 {
		t.Fatalf("missing database: %+v", report)
	}
	path := tokenDatabase(t, "CREATE TABLE unrelated (id INTEGER)")
	if report := ScanDatabase(path, "dim", 1); report.TokensTotal != 0 {
		t.Fatalf("missing ledger: %+v", report)
	}
	if report := ScanDatabase(path, "unknown", 1); report.TokensTotal != 0 {
		t.Fatalf("unknown schema: %+v", report)
	}
}

func TestMergeReportsSumsModelsAndEstimatedFlag(t *testing.T) {
	left := Report{Tokens24h: 10, TokensTotal: 10, Cost24h: 0.1, CostTotal: 0.1, CostEstimated: true, Models: map[string]ModelUsage{"a": {Model: "a", Tokens: 10, Cost: 0.1}}}
	right := Report{Tokens24h: 5, TokensTotal: 5, Cost24h: 0.2, CostTotal: 0.2, Models: map[string]ModelUsage{"a": {Model: "a", Tokens: 5, Cost: 0.2}, "b": {Model: "b", Tokens: 3}}}
	merged := MergeReports(left, right)
	if merged.Tokens24h != 15 || merged.CostTotal != 0.30000000000000004 || !merged.CostEstimated {
		t.Fatalf("merged: %+v", merged)
	}
	if merged.Models["a"].Tokens != 15 || merged.Models["b"].Tokens != 3 {
		t.Fatalf("models: %+v", merged.Models)
	}
}
