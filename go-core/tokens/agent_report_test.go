package tokens

import (
	"bytes"
	"database/sql"
	"encoding/json"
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
		Usage:       &UsageSummary{Tokens24h: 10, TokensTotal: 20, Cost24h: 0.1, CostTotal: 0.2},
		Models24h:   []ModelUsage{{Model: "a", Tokens: 10, Cost: 0.1}},
		ModelsTotal: []ModelUsage{{Model: "a", Tokens: 20, Cost: 0.2}},
		Hourly30d:   [][2]int64{{1000, 10}},
	}
	second := AgentReport{
		Usage:       &UsageSummary{Tokens24h: 5, TokensTotal: 5, Cost24h: 0.2, CostTotal: 0.2},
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

func TestAgentReportJSONDistinguishesZeroFromMissing(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	empty := BuildAgentReport(AgentSource{ID: "codex", Roots: []string{t.TempDir()}}, now)
	missing := BuildAgentReport(AgentSource{ID: "claude", Roots: []string{filepath.Join(t.TempDir(), "missing")}}, now)
	wrongSchema := tokenDatabase(t, "CREATE TABLE unrelated (id INTEGER)")
	unreadable := BuildAgentReport(AgentSource{ID: "dim", Database: &Database{Path: wrongSchema, Schema: "dim"}}, now)
	brokenRoot := t.TempDir()
	validRow := []byte("{\"type\":\"token_usage_record\",\"timestamp\":\"2026-06-15T09:59:00Z\",\"payload\":{\"response_id\":\"prefix\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n")
	brokenJSONL := append(validRow, bytes.Repeat([]byte("a"), 4*1024*1024+1)...)
	if err := os.WriteFile(filepath.Join(brokenRoot, "sessions.jsonl"), brokenJSONL, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := BuildAgentReport(AgentSource{ID: "claude", Roots: []string{brokenRoot}}, now)
	brokenLedger := tokenDatabase(t,
		"CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost)",
		"INSERT INTO usage_ledger VALUES ('2026-06-15T09:59:00Z', 'fixture', '{\"promptTokens\":20}', 0.5), ('2026-06-15T10:00:00Z', 'fixture', '{\"promptTokens\":25}', 'not numeric')",
	)
	brokenDatabase := BuildAgentReport(AgentSource{ID: "dim", Database: &Database{Path: brokenLedger, Schema: "dim"}}, now)
	for _, tc := range []struct {
		name        string
		report      AgentReport
		wantNull    bool
		wantMissing int
	}{
		{name: "no configured sources", report: MergeAgentReports(nil), wantNull: true},
		{name: "empty directory", report: empty},
		{name: "missing directory", report: missing, wantNull: true, wantMissing: 1},
		{name: "unreadable ledger", report: unreadable, wantNull: true, wantMissing: 1},
		{name: "JSONL fails after a valid row", report: broken, wantNull: true, wantMissing: 1},
		{name: "ledger fails after a valid row", report: brokenDatabase, wantNull: true, wantMissing: 1},
		{name: "all unreadable", report: MergeAgentReports([]AgentReport{missing, unreadable}), wantNull: true, wantMissing: 2},
		{name: "partial zero", report: MergeAgentReports([]AgentReport{missing, empty}), wantMissing: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.report)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Usage       *UsageSummary `json:"usage"`
				Unaccounted int           `json:"unaccounted"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if (got.Usage == nil) != tc.wantNull {
				t.Errorf("wire usage = %+v, want null = %t", got.Usage, tc.wantNull)
			}
			if got.Usage != nil && got.Usage.Tokens24h != 0 {
				t.Errorf("measured zero = %d", got.Usage.Tokens24h)
			}
			if tc.wantNull && (len(tc.report.Models24h) != 0 || len(tc.report.ModelsTotal) != 0 || len(tc.report.Hourly30d) != 0 ||
				tc.report.Context24h.UnmatchedTokens != 0 || tc.report.Context24h.MatchedTokens != 0 || len(tc.report.Context24h.Rows) != 0) {
				t.Errorf("an unreadable source must not publish partial models, hours, or context: %+v", tc.report)
			}
			if got.Unaccounted != tc.wantMissing {
				t.Errorf("unaccounted = %d, want %d", got.Unaccounted, tc.wantMissing)
			}
		})
	}
}
