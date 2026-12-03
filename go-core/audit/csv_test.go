package audit

import (
	"os"
	"strings"
	"testing"
	"time"
)

// fixtureMoment is the export timestamp the Rust fixture was recorded at.
// Rust and Go both render local time, so the instant is built from local
// wall-clock parts: a hard-coded UnixMilli only matches the recorder's
// timezone and fails on a UTC runner (CI runs in UTC).
// fixtureMoment pins the fixture's wall clock as UTC+8 explicitly. Using
// time.Local would be meaningless on a UTC runner: "local" and "UTC" would
// render identically there, so a regression that exported UTC would still pass.
func fixtureMoment() time.Time {
	return time.Date(2026, 6, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
}

func fixtureSnapshot(name, level string) Snapshot {
	cpu := 3.5
	pid := 4242
	return Snapshot{
		ID: strings.ToLower(name), Name: name, Level: level, PID: &pid, CPUPercent: &cpu,
		MemoryBytes: 512 * 1024 * 1024, Health: Health{Score: 100, GradeLabel: "健康"},
		TokenUsage:    &Usage{Tokens24h: 1_200_000, TokensTotal: 3_600_000, Cost24h: 0.42, CostTotal: 1.26},
		Observability: Observability{Code: "observed", Evidence: []string{"采样到了进程"}},
	}
}

func TestCSVMatchesRust(t *testing.T) {
	want, err := os.ReadFile("testdata/audit.csv")
	if err != nil {
		t.Fatal(err)
	}
	snapshots := []Snapshot{
		fixtureSnapshot("=HYPERLINK(\"http://x\",\"点我\")", "working"),
		fixtureSnapshot("正常工具", "idle"),
	}
	got := CSV(snapshots, fixtureMoment())
	if got.Content != string(want) {
		t.Fatalf("csv drift:\ngot:\n%s\nwant:\n%s", got.Content, want)
	}
	if !strings.HasPrefix(got.Filename, "AgentIsland_Audit_") {
		t.Fatalf("filename: %s", got.Filename)
	}
}
