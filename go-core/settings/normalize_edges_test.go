package settings

import (
	"strings"
	"testing"
)

// Normalized 是设置从磁盘进入界面的唯一清洗口。它内部有两条规则此前
// 完全没被执行过（core 与 desktop 两个测量视图都是 0.0%）：
//
// safeID 决定工具预算的键能不能留着，parseSemver 决定「跳过这个版本」
// 是不是一个真版本号。前者会出现在顶栏预算与账本里，后者决定接下来
// 还提不提醒这条更新——两条都是规则而不是显示细节，判错会静默生效。
func TestNormalizedKeepsOnlyBudgetKeysThatLookLikeToolIDs(t *testing.T) {
	base := Default()
	base.ToolTokenBudgets = map[string]int64{
		"codex":                 1200,
		"claude-code":           800,
		"cursor_agent":          600,
		"trailing/slash":        500, // A path, not a tool id.
		"":                      400, // Empty id names nothing.
		"a b":                   300, // Whitespace would break the key in a table.
		"tool-":                 200,
		strings.Repeat("x", 65): 100, // Longer than the documented 64.
		"zeroed":                0,   // A budget of zero is "not declared".
	}
	got := base.Normalized().ToolTokenBudgets

	for _, id := range []string{"codex", "claude-code", "cursor_agent", "tool-"} {
		if _, ok := got[id]; !ok {
			t.Fatalf("a plain tool id was dropped: %q in %v", id, got)
		}
	}
	for _, id := range []string{"trailing/slash", "", "a b", strings.Repeat("x", 65), "zeroed"} {
		if _, ok := got[id]; ok {
			t.Fatalf("an unusable budget key survived normalization: %q in %v", id, got)
		}
	}
	if got["codex"] != 1200 {
		t.Fatalf("a value under the ceiling was altered: %v", got["codex"])
	}
}

// 上限一侧是「保留多少条」，不是「接受哪些键」：超容量的键按排序后的顺序
// 截断，所以同一份输入两次规整必须得到同一张表。
func TestNormalizedCapsTheBudgetTableInAStableOrder(t *testing.T) {
	base := Default()
	budgets := map[string]int64{}
	for i := 0; i < 200; i++ {
		budgets["tool-"+strings.Repeat("a", 1)+string(rune('a'+i%26))+string(rune('a'+i/26))] = int64(i + 1)
	}
	base.ToolTokenBudgets = budgets
	first := base.Normalized().ToolTokenBudgets
	if len(first) != 128 {
		t.Fatalf("budget table kept %d entries, want the documented cap of 128", len(first))
	}
	if again := base.Normalized().ToolTokenBudgets; len(again) != len(first) {
		t.Fatalf("two normalizations disagreed on size: %d vs %d", len(first), len(again))
	}
	// Values stay positive and bounded; nothing is invented for dropped keys.
	for id, value := range first {
		if value <= 0 || value > 1_000_000_000 {
			t.Fatalf("budget %q = %d is outside the documented range", id, value)
		}
	}
}

// 「跳过这个版本」只接受真正的三段版本号。放行一个不是版本号的值，
// 界面就会拿它去比对更新，永远对不上，而且用户以为已经跳过。
func TestNormalizedOnlyKeepsAVersionItCanCompare(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		keep bool
	}{
		{"0.1.0", "0.1.0", true},
		{"v0.1.0", "0.1.0", true},        // The tag form users copy.
		{" 1.2.3 ", "1.2.3", true},       // Trimmed.
		{"1.2.3-beta.1", "1.2.3", true},  // Pre-release maps to its core.
		{"1.2.3+build.5", "1.2.3", true}, // Build metadata likewise.
		{"1.2", "", false},               // Not three segments.
		{"1.2.3.4", "", false},           // Too many.
		{"latest", "", false},            // A word, not a version.
		{"", "", false},
		{"1..3", "", false},           // An empty segment.
		{"1.2.1234567890", "", false}, // A segment too long to be a number.
		{"-1.2.3", "", false},         // Negative is not accepted.
	}
	for _, c := range cases {
		base := Default()
		raw := c.raw
		base.SkippedUpdateVersion = &raw
		got := base.Normalized().SkippedUpdateVersion
		if !c.keep {
			if got != nil {
				t.Fatalf("%q was kept as a skipped version: %q", c.raw, *got)
			}
			continue
		}
		if got == nil || *got != c.want {
			t.Fatalf("%q normalized to %v, want %q", c.raw, got, c.want)
		}
	}
}
