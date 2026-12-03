package audit

import (
	"os"
	"testing"
	"time"
)

func TestMarkdownMatchesRust(t *testing.T) {
	want, err := os.ReadFile("testdata/audit.md")
	if err != nil {
		t.Fatal(err)
	}
	snapshots := []Snapshot{
		fixtureSnapshot("=HYPERLINK(\"http://x\",\"点我\")", "working"),
		fixtureSnapshot("正常工具", "idle"),
	}
	snapshots[0].LevelLabel = "working"
	snapshots[1].LevelLabel = "idle"
	snapshots[0].MemoryText = "512 MB"
	snapshots[1].MemoryText = "512 MB"
	snapshots[0].Health.Suggestion = "一切正常"
	snapshots[1].Health.Suggestion = "一切正常"
	history := []Event{{ID: "e1", AgentID: "claude", AgentName: "Claude", EventType: "attention", Timestamp: time.Date(2023, 11, 15, 6, 13, 20, 0, time.Local).UnixMilli(), Duration: 75}}
	got := Markdown(snapshots, history, nil, fixtureMoment())
	if got.Content != string(want) {
		t.Fatalf("markdown drift:\ngot:\n%s\nwant:\n%s", got.Content, want)
	}
}
