package main

import (
	"strings"
	"testing"
	"time"

	"agentisland.local/desktop/internal/engine"
)

func topFixtureTime() time.Time {
	return time.Date(2026, 12, 2, 11, 20, 5, 0, time.UTC)
}

// TestDesktopTopRendersUnknownCPUAsDash pins the rule the board exists to
// respect: "not measured" and "idle" are different facts. Printing 0.0% for a
// process the sampler has no baseline for would tell the reader an agent is
// idle when nobody looked.
func TestDesktopTopRendersUnknownCPUAsDash(t *testing.T) {
	frame := renderTopFrame([]topRow{{
		Name: "Codex", State: "空闲", CPU: nil, Memory: "512.0 MB", Health: "良好", Tokens: "1.2K",
	}}, topFixtureTime())
	if strings.Contains(frame, "0.0%") {
		t.Fatalf("an unmeasured CPU must not be rendered as zero:\n%s", frame)
	}
	if !strings.Contains(frame, "—") {
		t.Fatalf("an unmeasured CPU must render as an em dash:\n%s", frame)
	}
	if !strings.Contains(frame, "Codex") || !strings.Contains(frame, "1.2K") {
		t.Fatalf("the row must still carry what was measured:\n%s", frame)
	}
}

// TestDesktopTopRendersMeasuredCPU keeps the other half honest: a real reading
// has to appear, otherwise the dash rule could be satisfied by never printing
// CPU at all.
func TestDesktopTopRendersMeasuredCPU(t *testing.T) {
	value := 12.34
	frame := renderTopFrame([]topRow{{
		Name: "Claude Code", State: "工作", CPU: &value, Memory: "1.0 GB", Health: "良好(92)",
	}}, topFixtureTime())
	if !strings.Contains(frame, "12.3%") {
		t.Fatalf("a measured CPU must be printed:\n%s", frame)
	}
}

// TestDesktopTopEmptyBoardSaysWhatEmptyMeans stops an empty table from reading
// as a clean bill of health: it means nothing was sampled, which is a different
// statement from "every agent is fine".
func TestDesktopTopEmptyBoardSaysWhatEmptyMeans(t *testing.T) {
	frame := renderTopFrame(nil, topFixtureTime())
	if !strings.Contains(frame, "没有正在运行的智能体") {
		t.Fatalf("an empty board must say so:\n%s", frame)
	}
	if !strings.Contains(frame, "不代表它们都健康") {
		t.Fatalf("an empty board must not imply health:\n%s", frame)
	}
}

// TestDesktopTopRowsRequireAValidCPUReading pins the join between the sampler's
// per-round validity set and the rows: a running process whose CPU was not
// measured keeps a nil CPU, and a pid that was measured keeps its value.
func TestDesktopTopRowsRequireAValidCPUReading(t *testing.T) {
	measured, unmeasured := 7, 8
	state := engine.State{Snapshots: []engine.Snapshot{
		{Name: "Measured", LevelLabel: "工作", ProcessRunning: true, PID: &measured, CPUPercent: 4.5, MemoryText: "10 MB"},
		{Name: "Unmeasured", LevelLabel: "工作", ProcessRunning: true, PID: &unmeasured, CPUPercent: 0, MemoryText: "10 MB"},
		{Name: "Offline", LevelLabel: "离线", ProcessRunning: false, CPUPercent: 0, MemoryText: "—"},
	}}
	rows := topRows(state, map[int]bool{measured: true})
	if len(rows) != 3 {
		t.Fatalf("every snapshot becomes a row: %+v", rows)
	}
	byName := map[string]topRow{}
	for _, row := range rows {
		byName[row.Name] = row
	}
	if byName["Measured"].CPU == nil || *byName["Measured"].CPU != 4.5 {
		t.Fatalf("a measured CPU must survive into the row: %+v", byName["Measured"])
	}
	if byName["Unmeasured"].CPU != nil {
		t.Fatalf("a zero without a valid reading must stay unknown: %+v", byName["Unmeasured"])
	}
	if byName["Offline"].CPU != nil {
		t.Fatalf("an offline process has no CPU reading at all: %+v", byName["Offline"])
	}
	// The board is sorted by name so two frames of the same state agree.
	if rows[0].Name != "Measured" || rows[1].Name != "Offline" || rows[2].Name != "Unmeasured" {
		t.Fatalf("rows must be sorted by name: %+v", rows)
	}
}

// TestDesktopTopDoesNotScoreAnOfflineAgent pins that the health column stays
// empty for a tool that is not running. The engine scores "not running" as
// 100/健康 because sleeping is the healthy state of a tool between sessions; on
// a board with one status column that reads as "this agent is fine", a claim
// nobody measured.
func TestDesktopTopDoesNotScoreAnOfflineAgent(t *testing.T) {
	pid := 9
	state := engine.State{Snapshots: []engine.Snapshot{
		{Name: "Sleeping", LevelLabel: "离线", ProcessRunning: false, MemoryText: "—",
			Health: engine.Health{Score: 100, Grade: "healthy", GradeLabel: "健康"}},
		{Name: "Running", LevelLabel: "工作中", ProcessRunning: true, PID: &pid, MemoryText: "10 MB",
			Health: engine.Health{Score: 92, Grade: "healthy", GradeLabel: "良好"}},
	}}
	rows := topRows(state, map[int]bool{pid: true})
	for _, row := range rows {
		if row.Name == "Sleeping" && row.Health != "" {
			t.Fatalf("an offline agent must not carry a health verdict: %+v", row)
		}
		if row.Name == "Running" && row.Health != "良好" {
			t.Fatalf("a running agent keeps its verdict: %+v", row)
		}
	}
	frame := renderTopFrame(rows, topFixtureTime())
	// The header names the column, so count verdicts only on the data line.
	for _, line := range strings.Split(frame, "\n") {
		if strings.HasPrefix(line, "Sleeping") && strings.Contains(line, "健康") {
			t.Fatalf("the sleeping agent's line must not carry a verdict:\n%s", frame)
		}
	}
}

// TestDesktopTopTokensFormatByMagnitude pins the three formatting bands. The
// token column is the only place a reader sees consumption at a glance; a
// 1.25M figure printed as raw digits is unreadable, and a 999 printed as
// "1.0K" would overstate it.
func TestDesktopTopTokensFormatByMagnitude(t *testing.T) {
	cases := []struct {
		tokens int64
		want   string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1.0K"},
		{1250, "1.2K"},
		{999_999, "1000.0K"},
		{1_000_000, "1.0M"},
		{1_250_000, "1.2M"},
	}
	for _, tc := range cases {
		if got := formatTokens(tc.tokens); got != tc.want {
			t.Errorf("formatTokens(%d) = %q, want %q", tc.tokens, got, tc.want)
		}
	}
}

// TestDesktopTopRowsCarryTokensOnlyWhenMeasured pins the join from a snapshot's
// token usage to the row's token column: a snapshot without a usage reading
// keeps the empty string (rendered as an em dash by the board), never "0" —
// "not measured" is not "nothing consumed", the same rule the CPU column obeys.
// A snapshot with a usage reading gets the formatted 24h token count.
func TestDesktopTopRowsCarryTokensOnlyWhenMeasured(t *testing.T) {
	measured := 11
	unmeasured := 12
	state := engine.State{Snapshots: []engine.Snapshot{
		{Name: "HasUsage", LevelLabel: "工作", ProcessRunning: true, PID: &measured, CPUPercent: 1, MemoryText: "10 MB",
			TokenUsage: &engine.TokenUsage{Tokens24h: 12500, Cost24h: 0.5}},
		{Name: "NoUsage", LevelLabel: "工作", ProcessRunning: true, PID: &unmeasured, CPUPercent: 1, MemoryText: "10 MB"},
	}}
	rows := topRows(state, map[int]bool{measured: true, unmeasured: true})
	if len(rows) != 2 {
		t.Fatalf("every snapshot becomes a row: %+v", rows)
	}
	for _, row := range rows {
		switch row.Name {
		case "HasUsage":
			if row.Tokens != "12.5K" {
				t.Fatalf("a measured usage must arrive formatted, got %q", row.Tokens)
			}
		case "NoUsage":
			if row.Tokens != "" {
				t.Fatalf("an unmeasured usage must stay empty, not zero: %q", row.Tokens)
			}
		}
	}
	frame := renderTopFrame(rows, topFixtureTime())
	for _, line := range strings.Split(frame, "\n") {
		if strings.HasPrefix(line, "NoUsage") {
			fields := strings.Fields(line)
			if len(fields) == 0 || fields[len(fields)-1] != "—" {
				t.Fatalf("the unmeasured token column must render as a dash, not zero:\n%s", frame)
			}
		}
		if strings.HasPrefix(line, "HasUsage") && !strings.Contains(line, "12.5K") {
			t.Fatalf("the measured token column must be printed:\n%s", frame)
		}
	}
}
