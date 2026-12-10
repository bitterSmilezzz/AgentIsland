package tokens

import (
	"testing"
)

func textPointer(value string) *string { return &value }

func contextReportOf(agentID string, rows ...ContextRow) ContextReport {
	matched := int64(0)
	for _, row := range rows {
		matched += row.Tokens
	}
	return ContextReport{MatchedTokens: matched, Rows: rows}
}

// A single agent's own report stops at ContextRowLimit and counts the rest as
// other_matched_tokens. Nothing asserted that limit before; removing it kept
// the whole package green.
func TestBuildContextReportCapsRowsAndKeepsTheRemainder(t *testing.T) {
	counts := map[ContextKey]int64{}
	for index := 0; index < ContextRowLimit+3; index++ {
		counts[ContextKey{Provider: "p", RequestedModel: "m" + string(rune('a'+index))}] = int64(index + 1)
	}
	report := BuildContextReport("agent", "Agent", 1000, counts)
	if len(report.Rows) != ContextRowLimit {
		t.Fatalf("expected %d rows, got %d", ContextRowLimit, len(report.Rows))
	}
	// The heaviest three survive; the three smallest fall into the remainder.
	var rowTokens int64
	for _, row := range report.Rows {
		rowTokens += row.Tokens
	}
	if report.OtherMatchedTokens != 1+2+3 {
		t.Fatalf("the overflow must be reported as other_matched_tokens: %d", report.OtherMatchedTokens)
	}
	if report.MatchedTokens != rowTokens+report.OtherMatchedTokens {
		t.Fatalf("matched must include the overflow: %d vs %d", report.MatchedTokens, rowTokens+report.OtherMatchedTokens)
	}
	if report.UnmatchedTokens != 1000-report.MatchedTokens {
		t.Fatalf("unmatched: %d", report.UnmatchedTokens)
	}
}

// The merged report applies the same cap across agents: the overflow of the
// combined list must be folded into other_matched_tokens, not dropped and not
// added twice.
func TestMergeContextReportsAppliesTheCapAcrossAgents(t *testing.T) {
	first := contextReportOf("a")
	second := contextReportOf("b")
	for index := 0; index < ContextRowLimit; index++ {
		first.Rows = append(first.Rows, ContextRow{AgentID: "a", AgentName: "A", Provider: textPointer("p"), Tokens: int64(100 + index)})
		second.Rows = append(second.Rows, ContextRow{AgentID: "b", AgentName: "B", Provider: textPointer("p"), Tokens: int64(10 + index)})
	}
	first.MatchedTokens = int64(0)
	for _, row := range first.Rows {
		first.MatchedTokens += row.Tokens
	}
	second.MatchedTokens = int64(0)
	for _, row := range second.Rows {
		second.MatchedTokens += row.Tokens
	}

	merged := MergeContextReports([]ContextReport{first, second})
	if len(merged.Rows) != ContextRowLimit {
		t.Fatalf("merged rows must stop at %d, got %d", ContextRowLimit, len(merged.Rows))
	}
	var kept int64
	for _, row := range merged.Rows {
		kept += row.Tokens
	}
	if merged.OtherMatchedTokens <= 0 {
		t.Fatalf("rows dropped by the merge cap must land in other_matched_tokens, got %d", merged.OtherMatchedTokens)
	}
	// Nothing may be lost or counted twice across the merge.
	before := first.MatchedTokens + second.MatchedTokens
	if merged.MatchedTokens != before {
		t.Fatalf("merged matched tokens must equal the sum of the inputs: %d vs %d", merged.MatchedTokens, before)
	}
	if merged.MatchedTokens != kept+merged.OtherMatchedTokens {
		t.Fatalf("matched must be kept rows plus the overflow: %d vs %d", merged.MatchedTokens, kept+merged.OtherMatchedTokens)
	}
}

// Ordering is by weight first, then by a stable tie-break so the panel does not
// shuffle between two equally heavy rows.
func TestMergeContextReportsOrdersByWeight(t *testing.T) {
	merged := MergeContextReports([]ContextReport{
		contextReportOf("a", ContextRow{AgentID: "a", AgentName: "A", Tokens: 5}, ContextRow{AgentID: "a2", AgentName: "A2", Tokens: 50}),
		contextReportOf("b", ContextRow{AgentID: "b", AgentName: "B", Tokens: 500}),
	})
	if len(merged.Rows) != 3 {
		t.Fatalf("rows: %+v", merged.Rows)
	}
	if merged.Rows[0].Tokens != 500 || merged.Rows[1].Tokens != 50 || merged.Rows[2].Tokens != 5 {
		t.Fatalf("merged rows must be ordered by weight: %+v", merged.Rows)
	}
	equal := MergeContextReports([]ContextReport{
		contextReportOf("z", ContextRow{AgentID: "z", AgentName: "Z", Tokens: 7}),
		contextReportOf("a", ContextRow{AgentID: "a", AgentName: "A", Tokens: 7}),
	})
	if equal.Rows[0].AgentID != "a" || equal.Rows[1].AgentID != "z" {
		t.Fatalf("equal weights must tie-break on agent id: %+v", equal.Rows)
	}
}

// 第三级 tie-break：同一 agent 同样重时按 provider 排。它同时定义了 nil 的位置——
// nil 渲染成空串，所以「没有记录 provider」的行排在真正有名字的行前面。
// 这一级此前没有断言：pointerText 这条比较从未被走到，而它一旦改成把 nil 当最大，
// 面板就会在两次合并之间换顺序，且没有任何用例会红。
func TestMergeContextReportsTieBreaksOnProviderWithNilFirst(t *testing.T) {
	beta := "beta"
	alpha := "alpha"
	// 输入顺序刻意与期望相反：没有这一级比较时，稳定排序会把 beta 留在最前，
	// 用例就会红——否则这条断言只是在复述「排序是稳定的」。
	merged := MergeContextReports([]ContextReport{
		contextReportOf("x", ContextRow{AgentID: "same", AgentName: "S", Tokens: 9, Provider: &beta}),
		contextReportOf("x", ContextRow{AgentID: "same", AgentName: "S", Tokens: 9, Provider: &alpha}),
		contextReportOf("x", ContextRow{AgentID: "same", AgentName: "S", Tokens: 9}),
	})
	if len(merged.Rows) != 3 {
		t.Fatalf("rows: %+v", merged.Rows)
	}
	if merged.Rows[0].Provider != nil {
		t.Errorf("a row with no recorded provider sorts first: %+v", merged.Rows[0].Provider)
	}
	if *merged.Rows[1].Provider != "alpha" || *merged.Rows[2].Provider != "beta" {
		t.Errorf("providers must be ordered by name: %v, %v", *merged.Rows[1].Provider, *merged.Rows[2].Provider)
	}
}

// 单独检验 provider 这一级本身：不含 nil 时，反序输入必须被 name 排回来。
// 前一条用例把 nil 的位置和 provider 顺序放在一起验，两处变异都会先撞上
// 「nil 排第一」那条断言，provider 之间的顺序反而没被单独证到。
func TestMergeContextReportsOrdersTwoNamedProvidersByName(t *testing.T) {
	beta, alpha := "beta", "alpha"
	merged := MergeContextReports([]ContextReport{
		contextReportOf("x", ContextRow{AgentID: "same", AgentName: "S", Tokens: 9, Provider: &beta}),
		contextReportOf("x", ContextRow{AgentID: "same", AgentName: "S", Tokens: 9, Provider: &alpha}),
	})
	if len(merged.Rows) != 2 {
		t.Fatalf("rows: %+v", merged.Rows)
	}
	if merged.Rows[0].Provider == nil || *merged.Rows[0].Provider != "alpha" {
		t.Errorf("providers must be ordered by name, got %v first", merged.Rows[0].Provider)
	}
	if merged.Rows[1].Provider == nil || *merged.Rows[1].Provider != "beta" {
		t.Errorf("providers must be ordered by name, got %v second", merged.Rows[1].Provider)
	}
}
