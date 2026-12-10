package report

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/tokens"
)

// CONTEXT「Token 数据覆盖」要求合计旁边写出「几个源没计入」。
// 现在 BuildTimelineSources 把「不可用且本期零」的源直接 continue 掉，
// 它既不进 Sources，也没有任何地方记下它的存在，于是报表读者看不到
// 「这台机器根本没看着某个工具」。本判据把这件事钉住。
func TestTimelineAccountsForSourcesItCannotRead(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "dim.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO usage_ledger VALUES (?, 'dim-model', '{\"promptTokens\":100,\"cacheReadTokens\":20,\"completionTokens\":10}', 0.5)", now.Format("2006-01-02T15:04:05.000Z")); err != nil {
		t.Fatal(err)
	}
	// 一个可读的源，一个根目录不存在的源。
	timeline := BuildTimelineSources(
		map[string][]string{"ghost": {filepath.Join(t.TempDir(), "nowhere")}},
		map[string]tokens.Database{"dim": {Path: path, Schema: "dim"}},
		"day", now,
	)
	if timeline.Tokens != 90 {
		t.Fatalf("the readable source must still be counted: %+v", timeline)
	}
	if timeline.Unaccounted != 1 {
		t.Fatalf("one source could not be read and must be reported: %+v", timeline)
	}
	markdown := Markdown(timeline, 0, 0, now).Content
	if !strings.Contains(markdown, "1 个源没计入") {
		t.Fatalf("the totals must say how many sources were left out:\n%s", markdown)
	}
}
