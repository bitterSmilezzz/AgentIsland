package capabilities

import (
	"strings"
	"testing"
)

// EditTable 在生产路径上可达：go-core/provider/apply.go 用它写 Codex 的 model_providers 表，
// go-core/mcp/preview.go 用它写 mcp_servers 表。既有测试只覆盖了它的**拒绝**分支
// （根路径、表不存在、跨度被移动），真正做改写的那条 —— 普通表格走 editBlock、
// 内联表走 editInline —— 语句覆盖是 0.0%。
//
// 这两个函数要处理的边界比「拒绝」多得多：删键要整行删掉、改键只换值不动键、
// 新增键要插在表体末尾、内联表要在 `{ ... }` 里面做同样的三件事、
// 末尾没有换行时插入要自己补一个。这些都没被执行过。

func parseTable(t *testing.T, text string) *Table {
	t.Helper()
	table, err := ParseTOML(text)
	if err != nil {
		t.Fatalf("fixture must parse: %v", err)
	}
	return table
}

// 普通表格：改一个已存在的键、加一个新键、删一个键。
func TestEditTableRewritesAWholeTableBody(t *testing.T) {
	const original = "[mcp_servers.alpha]\ncommand = \"old\"\nargs = [\"a\"]\nkeep = 1\n\n[other]\nx = 1\n"
	table := parseTable(t, original)
	updated, err := table.EditTable(original,
		[]string{"mcp_servers", "alpha"},
		[]Field{{Key: "command", Value: `"new"`}, {Key: "env", Value: `"K=V"`}},
		[]string{"args"},
	)
	if err != nil {
		t.Fatalf("a whole-table edit must succeed: %v", err)
	}
	// 改的键换了值。
	if !strings.Contains(updated, `command = "new"`) {
		t.Fatalf("the existing key must take the new value:\n%s", updated)
	}
	// 删的键整行不在了。
	if strings.Contains(updated, "args") {
		t.Fatalf("a removed key must not survive:\n%s", updated)
	}
	// 新键插进了这张表里，而且带表名前缀。
	if !strings.Contains(updated, "env = ") {
		t.Fatalf("a new key must be inserted:\n%s", updated)
	}
	// 表外的内容一字不动。
	if !strings.Contains(updated, "[other]\nx = 1") {
		t.Fatalf("content outside the table must not move:\n%s", updated)
	}
	// 而改动之后仍然解析得回来——写坏的 TOML 比不改更糟。
	if _, err := ParseTOML(updated); err != nil {
		t.Fatalf("the rewritten text must stay parseable: %v\n%s", err, updated)
	}
}

// 末尾没有换行时插入要自己补一个，否则新键会和上一个值粘成一行。
func TestEditTableAppendsAfterAnUnterminatedLastLine(t *testing.T) {
	const original = "[mcp_servers.alpha]\ncommand = \"old\""
	table := parseTable(t, original)
	updated, err := table.EditTable(original, []string{"mcp_servers", "alpha"},
		[]Field{{Key: "args", Value: `["a"]`}}, nil)
	if err != nil {
		t.Fatalf("editing an unterminated table must succeed: %v", err)
	}
	if !strings.Contains(updated, "command = \"old\"\n") {
		t.Fatalf("a newline must separate the old line from the new one: %q", updated)
	}
	if _, err := ParseTOML(updated); err != nil {
		t.Fatalf("the rewritten text must stay parseable: %v\n%s", err, updated)
	}
}

// 内联表：同样的三件事发生在 `{ ... }` 里面。
func TestEditTableRewritesAnInlineTable(t *testing.T) {
	const original = "alpha = { command = \"old\", args = [\"a\"] }\n"
	table := parseTable(t, original)
	updated, err := table.EditTable(original, []string{"alpha"},
		[]Field{{Key: "command", Value: `"new"`}, {Key: "env", Value: `"K=V"`}},
		[]string{"args"},
	)
	if err != nil {
		t.Fatalf("an inline table edit must succeed: %v", err)
	}
	if !strings.Contains(updated, `command = "new"`) || strings.Contains(updated, "args") {
		t.Fatalf("inline edits must rewrite and remove in place: %q", updated)
	}
	if !strings.Contains(updated, "env = ") {
		t.Fatalf("an inline new key must be inserted: %q", updated)
	}
	if _, err := ParseTOML(updated); err != nil {
		t.Fatalf("the rewritten inline table must stay parseable: %v\n%s", err, updated)
	}
}
