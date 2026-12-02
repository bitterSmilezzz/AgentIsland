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
