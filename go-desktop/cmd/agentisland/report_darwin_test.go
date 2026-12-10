package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestSamplerBuildsAgentUsageReport(t *testing.T) {
	home := t.TempDir()
	now := time.Now().UTC()
	root := filepath.Join(home, ".codex", "sessions")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	stamp := now.Add(-time.Minute).Format("2006-01-02T15:04:05.000Z")
	line := "{\"timestamp\":\"" + stamp + "\",\"id\":\"one\",\"model\":\"gpt-5\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}"
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(home, ".dimcode", "v2", "dimcode.sqlite")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO usage_ledger VALUES (?, 'dim-model', ?, 0.5)", stamp, `{"promptTokens":100,"cacheReadTokens":20,"completionTokens":10}`); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler(home, home)
	for _, profile := range sampler.profiles {
		if profile.ID == "dim" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	report := sampler.tokenReport("dim", nil)
	if report.Usage.Tokens24h != 90 || report.Usage.CostTotal != 0.5 {
		t.Fatalf("dim report: %+v", report.Usage)
	}
	if len(report.Models24h) != 1 || report.Models24h[0].Model != "dim-model" {
		t.Fatalf("dim models: %+v", report.Models24h)
	}
	if len(report.Hourly30d) == 0 {
		t.Fatalf("hourly buckets missing: %+v", report.Hourly30d)
	}
	all := sampler.tokenReport("", nil)
	if all.Usage.Tokens24h < 90 {
		t.Fatalf("aggregate report: %+v", all.Usage)
	}

	t.Run("concurrent reports use their own settings", func(t *testing.T) {
		var requests sync.WaitGroup
		start := make(chan struct{})
		for _, tc := range []struct {
			disabled []string
			want     int64
		}{
			{want: 90},
			{disabled: []string{"dim"}, want: 0},
		} {
			requests.Go(func() {
				<-start
				got := sampler.tokenReport("", tc.disabled).Usage
				if len(tc.disabled) != 0 {
					if got != nil {
						t.Errorf("disabled agents %v: got usage %+v with no remaining sources", tc.disabled, got)
					}
				} else if got == nil || got.Tokens24h != tc.want {
					t.Errorf("disabled agents %v: got %+v, want %v tokens", tc.disabled, got, tc.want)
				}
			})
		}
		close(start)
		requests.Wait()
	})
}

func TestZCodeUsagePrefersCanonicalLedger(t *testing.T) {
	now := time.Now().UTC()
	stamp := now.Add(-time.Minute)
	for _, tc := range []struct {
		name  string
		table string
		row   bool
		want  int64
		cost  float64
		model string
	}{
		{name: "canonical ledger", table: "message", row: true, want: 90, cost: 0.5, model: "canonical-model"},
		{name: "empty canonical ledger", table: "message"},
		{name: "unreadable schema falls back", table: "unrelated", want: 45, model: "rollout-model"},
		{name: "missing database falls back", want: 45, model: "rollout-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			base := filepath.Join(home, ".zcode", "cli")
			rollout := filepath.Join(base, "rollout")
			if err := os.MkdirAll(rollout, 0o700); err != nil {
				t.Fatal(err)
			}
			line := fmt.Sprintf(`{"timestamp":%q,"requestId":"mirror-1","model":{"modelId":"rollout-model"},"response":{"usage":{"inputTokens":50,"outputTokens":10,"cacheReadTokens":15}}}`, stamp.Format(time.RFC3339Nano))
			if err := os.WriteFile(filepath.Join(rollout, "usage.jsonl"), []byte(line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.table != "" {
				dir := filepath.Join(base, "db")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", filepath.Join(dir, "db.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				if _, err := db.Exec("CREATE TABLE " + tc.table + " (time_created INTEGER, data TEXT)"); err != nil {
					t.Fatal(err)
				}
				if tc.row {
					if _, err := db.Exec("INSERT INTO message VALUES (?, ?)", stamp.UnixMilli(),
						`{"role":"assistant","modelID":"canonical-model","tokens":{"input":100,"output":10,"cache":{"read":20}},"cost":0.5}`); err != nil {
						t.Fatal(err)
					}
				}
			}

			sampler := newProcessSampler("", home)
			state := sampler.snapshotSamples(nil, now, settings.Default())
			if got := state.GrandTotal; got == nil || got.Tokens24h != tc.want || got.TokensTotal != tc.want || got.Cost24h != tc.cost || got.CostTotal != tc.cost {
				t.Errorf("live usage = %+v, want %d tokens at cost %.2f", got, tc.want, tc.cost)
			}
			usage := sampler.tokenUsage["zcode"]
			if usage == nil || usage.Tokens24h != tc.want {
				t.Errorf("snapshot must carry measured usage, including zero: %+v", usage)
			}
			detail := sampler.tokenReport("zcode", nil)
			if got := detail.Usage; got == nil || got.Tokens24h != tc.want || got.TokensTotal != tc.want || got.Cost24h != tc.cost || got.CostTotal != tc.cost {
				t.Errorf("analysis usage = %+v, want %d tokens at cost %.2f", got, tc.want, tc.cost)
			}
			if tc.model == "" {
				if len(detail.Models24h) != 0 || len(detail.Hourly30d) != 0 {
					t.Errorf("empty canonical analysis includes mirror models or hours: %v / %v", detail.Models24h, detail.Hourly30d)
				}
			} else if len(detail.Models24h) != 1 || detail.Models24h[0].Model != tc.model || len(detail.Hourly30d) != 1 || detail.Hourly30d[0][1] != tc.want {
				t.Errorf("analysis models and hours = %v / %v, want only %s and %d tokens", detail.Models24h, detail.Hourly30d, tc.model, tc.want)
			}
			timeline := sampler.tokenTimeline("day")
			if timeline.Tokens != tc.want || timeline.Cost != tc.cost || len(timeline.Sources) != 1 || !timeline.Sources[0].IsAvailable {
				t.Errorf("export timeline = %+v, want a readable source with %d tokens at cost %.2f", timeline, tc.want, tc.cost)
			}
		})
	}
}

func TestTokenForecastRequiresReadingsFromEveryEnabledUsageSource(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	sampler := &processSampler{
		profiles:   []agents.AgentProfile{{ID: "codex"}, {ID: "claude"}, {ID: "untracked"}},
		tokenRoots: map[string][]string{"codex": {"codex-sessions"}, "claude": {"claude-projects"}},
	}
	current := settings.Default()
	state := engine.State{Snapshots: []engine.Snapshot{{ID: "codex"}, {ID: "claude"}, {ID: "untracked"}}}
	if got := sampler.tokenForecast(state, current, now); got != nil {
		t.Fatalf("no readings must not produce a forecast: %+v", got)
	}
	state.Snapshots[0].TokenUsage = &engine.TokenUsage{Tokens24h: 45, Cost24h: 0.5}
	if got := sampler.tokenForecast(state, current, now); got != nil {
		t.Fatalf("a partial total must not produce a forecast: %+v", got)
	}
	state.Snapshots[1].TokenUsage = &engine.TokenUsage{Tokens24h: 5}
	if got := sampler.tokenForecast(state, current, now); got == nil || got.ProjectedMonthEndTokens != 1500 || got.ProjectedMonthEndCost != 15 {
		t.Fatalf("complete readings must preserve the forecast: %+v", got)
	}
	current.DisabledAgents = []string{"codex"}
	state.Snapshots[1].TokenUsage = &engine.TokenUsage{}
	if got := sampler.tokenForecast(state, current, now); got == nil || got.ProjectedMonthEndTokens != 0 || got.ProjectedMonthEndCost != 0 {
		t.Fatalf("measured zero must remain valid and disabled usage must be excluded: %+v", got)
	}
	current.DisabledAgents = []string{"codex", "claude"}
	if got := sampler.tokenForecast(state, current, now); got != nil {
		t.Fatalf("no enabled sources must not produce a forecast: %+v", got)
	}
}
