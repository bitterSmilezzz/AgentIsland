package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentisland.local/core/agents"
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
				if got := sampler.tokenReport("", tc.disabled).Usage.Tokens24h; got != tc.want {
					t.Errorf("disabled agents %v: got %v tokens, want %v", tc.disabled, got, tc.want)
				}
			})
		}
		close(start)
		requests.Wait()
	})
}
