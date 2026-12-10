package report

import (
	"encoding/csv"
	"strings"
	"testing"
	"time"
)

// CONTEXT「Token 数据覆盖」要求所有对外表面都能分辨「没查到」与「确实是零」。
// Markdown 与 CSV 是两个导出出口：读者拿到的是一份文件，不能只在界面上说明。
func TestExportsStateHowManySourcesWereLeftOut(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	timeline := Timeline{
		Range: "day", Tokens: 90, Cost: 0.5, Unaccounted: 2,
		Sources: []SourceUsage{{AgentID: "codex", Tokens: 90, Cost: 0.5, IsAvailable: true}},
	}
	if markdown := Markdown(timeline, 0, 0, now).Content; !strings.Contains(markdown, "2 个源没计入") {
		t.Fatalf("Markdown must state the count:\n%s", markdown)
	}
	content := CSV(timeline, now).Content
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(content, "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV export: %v", err)
	}
	if len(records) != 3 || len(records[0]) != 6 {
		t.Fatalf("want a six-column header, source, and coverage note, got %v", records)
	}
	if source := records[1]; source[2] != "codex" || source[3] != "90" || source[5] != "已连接" {
		t.Fatalf("unexpected source row: %v", source)
	}
	note := records[2]
	if note[2] != "" || note[3] != "" || note[4] != "" || !strings.Contains(note[5], "2 个源没计入") {
		t.Fatalf("want count in the status column and empty Agent, Tokens and cost, got %v", note)
	}
	// When everything could be read, neither export invents a note.
	clean := Timeline{Range: "day", Tokens: 10, Cost: 0.1}
	for name, content := range map[string]string{
		"markdown": Markdown(clean, 0, 0, now).Content,
		"csv":      CSV(clean, now).Content,
	} {
		if strings.Contains(content, "没计入") {
			t.Fatalf("%s must stay silent when nothing was left out:\n%s", name, content)
		}
	}
}
