package report

import (
	"strings"
	"testing"
	"time"
)

// CONTEXT「Token 数据覆盖」要求所有对外表面都能分辨「没查到」与「确实是零」。
// Markdown 与 CSV 是两个导出出口：读者拿到的是一份文件，不能只在界面上说明。
func TestExportsStateHowManySourcesWereLeftOut(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	timeline := Timeline{Range: "day", Tokens: 90, Cost: 0.5, Unaccounted: 2}
	if markdown := Markdown(timeline, 0, 0, now).Content; !strings.Contains(markdown, "2 个源没计入") {
		t.Fatalf("Markdown must state the count:\n%s", markdown)
	}
	if csv := CSV(timeline, now).Content; !strings.Contains(csv, "2 个源没计入") {
		t.Fatalf("CSV must state the count too:\n%s", csv)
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
