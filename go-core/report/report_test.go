package report

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestExportsMatchRust(t *testing.T) {
	data, err := os.ReadFile("testdata/report.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Kind     string `json:"kind"`
		Filename string `json:"filename"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 2 {
		t.Fatalf("fixture: %v (%d)", err, len(rows))
	}
	timeline := Timeline{Range: "day", Tokens: 2050, Cost: 0.0075, Sources: []SourceUsage{
		{AgentID: "claude", Tokens: 1250, Cost: 0.0075, IsAvailable: true},
		{AgentID: "unknown-agent", Tokens: 800, Cost: 0, IsAvailable: false},
	}}
	// The fixture is rendered in local time (same as the Rust export), so the
	// instant is built from local wall-clock parts. A hard-coded UnixMilli only
	// matches the recorder's timezone and fails on a UTC runner (CI runs UTC).
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	exports := map[string]Export{
		"markdown": Markdown(timeline, 9000, 0.03, now),
		"csv":      CSV(timeline, now),
	}
	for _, row := range rows {
		got, ok := exports[row.Kind]
		if !ok {
			t.Fatalf("unknown kind %s", row.Kind)
		}
		if got.Filename != row.Filename || got.Content != row.Content {
			t.Fatalf("%s drift:\ngot:\n%s\nwant:\n%s", row.Kind, got.Content, row.Content)
		}
	}
}
