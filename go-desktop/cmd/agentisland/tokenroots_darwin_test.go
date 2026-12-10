package main

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/report"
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

func TestSamplerAndExportsDistinguishEmptyFromUnreadableJSONL(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name            string
		createDirectory bool
		brokenFile      bool
		readable        bool
	}{
		{name: "missing directory"},
		{name: "readable empty directory", createDirectory: true, readable: true},
		{name: "file scan fails", createDirectory: true, brokenFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "sessions")
			if tc.createDirectory {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			var validRow []byte
			if tc.brokenFile {
				validRow = []byte("{\"type\":\"token_usage_record\",\"timestamp\":\"" + now.Add(-time.Minute).Format(time.RFC3339Nano) + "\",\"payload\":{\"response_id\":\"prefix\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n")
				brokenJSONL := append(validRow, bytes.Repeat([]byte("x"), 4*1024*1024+1)...)
				if err := os.WriteFile(filepath.Join(dir, "usage.jsonl"), brokenJSONL, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			sampler := newProcessSampler(home, "")
			state := sampler.snapshotSamples(nil, now, settings.Default())
			found := false
			for _, snapshot := range state.Snapshots {
				if snapshot.ID == "codex" {
					found = true
					usage := snapshot.TokenUsage
					if (usage != nil) != tc.readable || (usage != nil && usage.Tokens24h != 0) {
						t.Errorf("live usage = %+v, want measured zero = %t", usage, tc.readable)
					}
				}
			}
			if !found {
				t.Fatal("Codex snapshot missing")
			}

			timeline := sampler.tokenTimeline("day")
			markdown := report.Markdown(timeline, 0, 0, now).Content
			csvText := strings.TrimPrefix(report.CSV(timeline, now).Content, "\ufeff")
			rows, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
			if err != nil || len(rows) != 2 || len(rows[1]) != 6 {
				t.Fatalf("CSV must contain a header and one six-column row: %v, %v", rows, err)
			}
			if tc.readable {
				if timeline.Unaccounted != 0 || len(timeline.Sources) != 1 || !timeline.Sources[0].IsAvailable {
					t.Errorf("readable export = %+v, want one measured source", timeline)
				}
				if row := rows[1]; row[2] != "codex" || row[3] != "0" || row[5] != "已连接" {
					t.Errorf("readable CSV = %v, want measured zero", row)
				}
				if !strings.Contains(markdown, "周期内 Token 消耗：**0** (0 tokens)") {
					t.Errorf("empty readable export must state zero tokens: %s", markdown)
				}
			} else {
				if timeline.Unaccounted != 1 || len(timeline.Sources) != 0 {
					t.Errorf("unreadable export = %+v, want one unaccounted source", timeline)
				}
				if row := rows[1]; row[2] != "" || row[3] != "" || row[4] != "" || !strings.Contains(row[5], "1 个源没计入") {
					t.Errorf("unreadable CSV = %v, want absent usage fields and the missing count", row)
				}
				if !strings.Contains(markdown, "周期内 Token 消耗：—") || !strings.Contains(markdown, "周期内费用估算：—") || !strings.Contains(markdown, "累计历史总用量：—") || !strings.Contains(markdown, "1 个源没计入") {
					t.Errorf("unreadable export must preserve unknown usage: %s", markdown)
				}
			}
			if tc.brokenFile {
				if err := os.WriteFile(filepath.Join(dir, "usage.jsonl"), validRow, 0o600); err != nil {
					t.Fatal(err)
				}
				state = sampler.snapshotSamples(nil, now.Add(time.Minute), settings.Default())
				if state.GrandTotal == nil || state.GrandTotal.Tokens24h != 15 {
					t.Errorf("successful rescan must recover 15 tokens: %+v", state.GrandTotal)
				}
				recovered := sampler.tokenTimeline("day")
				if recovered.Unaccounted != 0 || recovered.Tokens != 15 {
					t.Errorf("successful rescan must restore the export: %+v", recovered)
				}
			}
		})
	}
}
