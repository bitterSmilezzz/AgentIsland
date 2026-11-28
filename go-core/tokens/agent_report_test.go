package tokens

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildAgentReportReadsJSONLAndDatabase(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	root := t.TempDir()
	meta := "{\"type\":\"session_meta\",\"payload\":{\"id\":\"thread-one\",\"session_id\":\"session-one\",\"model_provider\":\"provider-one\"}}"
	turn := "{\"type\":\"turn_context\",\"payload\":{\"turn_id\":\"turn-one\",\"model\":\"model-one\"}}"
	usage := "{\"type\":\"token_usage_record\",\"payload\":{\"thread_id\":\"thread-one\",\"session_id\":\"session-one\",\"turn_id\":\"turn-one\",\"response_id\":\"response-one\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}}"
	body := meta + "\n" + turn + "\n" + usage + "\n"
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "dim.sqlite")
	db, err := sql.Open("sqlite", dbPath)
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
	report := BuildAgentReport(AgentSource{
		ID:       "dim",
		Name:     "DimAgent",
		Roots:    []string{root},
		Database: &Database{Path: dbPath, Schema: "dim"},
	}, now)
	if report.Usage.Tokens24h != 210 {
		t.Fatalf("usage: %+v", report.Usage)
	}
	if len(report.Models24h) != 2 {
		t.Fatalf("models: %+v", report.Models24h)
	}
	if report.Models24h[0].Tokens != 120 {
		t.Fatalf("model order: %+v", report.Models24h)
	}
	if report.Usage.CostTotal != 0.5 || report.Usage.CostEstimated {
		t.Fatalf("recorded cost must stay unmarked: %+v", report.Usage)
	}
	if len(report.Hourly30d) == 0 {
		t.Fatalf("hourly buckets missing: %+v", report.Hourly30d)
	}
	if report.Context24h.MatchedTokens != 120 || report.Context24h.UnmatchedTokens != 90 {
		t.Fatalf("context: %+v", report.Context24h)
	}
	if len(report.Context24h.Rows) != 1 || report.Context24h.Rows[0].Provider == nil || *report.Context24h.Rows[0].Provider != "provider-one" {
		t.Fatalf("context rows: %+v", report.Context24h.Rows)
	}
}

func TestBuildAgentReportRejectsMismatchedContext(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	root := t.TempDir()
	lines := []string{
		"{\"type\":\"session_meta\",\"payload\":{\"id\":\"thread-one\",\"session_id\":\"session-one\",\"model_provider\":\"provider-one\"}}",
		"{\"type\":\"turn_context\",\"payload\":{\"turn_id\":\"turn-one\",\"model\":\"model-one\"}}",
		"{\"type\":\"token_usage_record\",\"payload\":{\"thread_id\":\"other-thread\",\"session_id\":\"session-one\",\"turn_id\":\"turn-one\",\"response_id\":\"response-one\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}}",
	}
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(lines[0]+"\n"+lines[1]+"\n"+lines[2]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := BuildAgentReport(AgentSource{ID: "codex", Name: "Codex", Roots: []string{root}}, now)
	if report.Context24h.MatchedTokens != 0 || report.Context24h.UnmatchedTokens != report.Usage.Tokens24h {
		t.Fatalf("mismatched context must stay unmatched: %+v", report.Context24h)
	}
}

func TestMergeAgentReportsAggregates(t *testing.T) {
	first := AgentReport{
		Usage:       UsageSummary{Tokens24h: 10, TokensTotal: 20, Cost24h: 0.1, CostTotal: 0.2},
		Models24h:   []ModelUsage{{Model: "a", Tokens: 10, Cost: 0.1}},
		ModelsTotal: []ModelUsage{{Model: "a", Tokens: 20, Cost: 0.2}},
		Hourly30d:   [][2]int64{{1000, 10}},
	}
	second := AgentReport{
		Usage:       UsageSummary{Tokens24h: 5, TokensTotal: 5, Cost24h: 0.2, CostTotal: 0.2},
		Models24h:   []ModelUsage{{Model: "a", Tokens: 5, Cost: 0.2}, {Model: "b", Tokens: 3}},
		ModelsTotal: []ModelUsage{{Model: "b", Tokens: 3}},
		Hourly30d:   [][2]int64{{1000, 5}, {2000, 3}},
	}
	merged := MergeAgentReports([]AgentReport{first, second})
	if merged.Usage.Tokens24h != 15 || merged.Usage.TokensTotal != 25 {
		t.Fatalf("usage: %+v", merged.Usage)
	}
	if len(merged.Models24h) != 2 || merged.Models24h[0].Tokens != 15 {
		t.Fatalf("models: %+v", merged.Models24h)
	}
	if len(merged.Hourly30d) != 2 || merged.Hourly30d[0][1] != 15 {
		t.Fatalf("hourly: %+v", merged.Hourly30d)
	}
}
