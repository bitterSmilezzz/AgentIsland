package settings

import (
	"fmt"
	"strings"
	"testing"
)

func TestNormalizedKeepsOnlyBudgetKeysThatLookLikeToolIDs(t *testing.T) {
	base := Default()
	longestID := strings.Repeat("x", 64)
	overlongID := longestID + "x"
	valid := map[string]int64{"codex": 1200, "claude-code": 800, "Cursor_2": 600, longestID: 200}
	invalid := map[string]int64{"trailing/slash": 500, "": 400, "a b": 300, overlongID: 100, "zeroed": 0, "negative": -1}
	for id, value := range valid {
		base.ToolTokenBudgets[id] = value
	}
	for id, value := range invalid {
		base.ToolTokenBudgets[id] = value
	}

	got := base.Normalized().ToolTokenBudgets
	for id, want := range valid {
		if got[id] != want {
			t.Errorf("budget for %q = %d, want %d", id, got[id], want)
		}
	}
	for id := range invalid {
		if _, ok := got[id]; ok {
			t.Errorf("unusable budget key survived normalization: %q", id)
		}
	}
}

func TestNormalizedCapsTheBudgetTableInAStableOrder(t *testing.T) {
	base := Default()
	for i := 199; i >= 0; i-- {
		base.ToolTokenBudgets[fmt.Sprintf("tool-%03d", i)] = int64(i + 1)
	}
	base.ToolTokenBudgets["tool-000"] = 1_000_000_001
	base.ToolTokenBudgets["!invalid-before-valid-keys"] = 1

	got := base.Normalized().ToolTokenBudgets
	if len(got) != 128 {
		t.Fatalf("budget table kept %d entries, want 128", len(got))
	}
	if got["tool-000"] != 1_000_000_000 {
		t.Errorf("budget for tool-000 = %d, want the capped value", got["tool-000"])
	}
	for i := 1; i < 128; i++ {
		id := fmt.Sprintf("tool-%03d", i)
		if got[id] != int64(i+1) {
			t.Fatalf("budget for %q = %d, want %d among the first 128 valid keys", id, got[id], i+1)
		}
	}
}

func TestNormalizedOnlyKeepsAVersionItCanCompare(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"plain", "0.1.0", "0.1.0"},
		{"tag", "v0.1.0", "0.1.0"},
		{"whitespace", " 1.2.3 ", "1.2.3"},
		{"prerelease", "1.2.3-beta.1", "1.2.3"},
		{"metadata", "1.2.3+build.5", "1.2.3"},
		{"missing segment", "1.2", ""},
		{"extra segment", strings.Join([]string{"1", "2", "3", "4"}, "."), ""},
		{"empty version", "", ""},
		{"empty segment", "1..3", ""},
		{"long segment", "1.2.1234567890", ""},
		{"negative segment", "-1.2.3", ""},
		{"nonnumeric segment", "1.second.3", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := Default()
			base.SkippedUpdateVersion = &c.raw
			got := base.Normalized().SkippedUpdateVersion
			if c.want == "" {
				if got != nil {
					t.Fatalf("%q was kept as a skipped version: %q", c.raw, *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("%q was discarded, want %q", c.raw, c.want)
			}
			if *got != c.want {
				t.Fatalf("%q normalized to %q, want %q", c.raw, *got, c.want)
			}
		})
	}
}
