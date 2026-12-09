package tokens

import (
	"path/filepath"
	"strings"
	"testing"
)

// GW-08 矩阵里挂着「跨根不双计」一格。既有用例只覆盖「同一根下多文件去重」，
// 从没传过重复或互相嵌套的根——而调用方真的会这样做：
// 用户把 ~/.codex 与 ~/.codex/sessions 一起列进来、或两个配置项指向同一处。
// 那种情形下同一个文件会被扫两遍，若不按住就会把用量算成两倍。

const crossRootCodex = `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_x","usage":{"input_tokens":1200,"cached_input_tokens":500,"output_tokens":100}}}`

func TestRepeatedRootsDoNotDoubleCount(t *testing.T) {
	now := int64(1781488800000)
	root := t.TempDir()
	writeLines(t, filepath.Join(root, "sessions", "one.jsonl"), []string{crossRootCodex})

	// 一个根，基线。
	single := ScanRoots([]string{root}, now)
	if single.TokensTotal == 0 {
		t.Fatalf("the fixture must carry usage: %+v", single)
	}

	for _, roots := range [][]string{
		{root, root},                            // 同一个根写两遍
		{root, filepath.Join(root, "sessions")}, // 嵌套子根
		{filepath.Join(root, "sessions"), root}, // 反过来
	} {
		t.Run(strings.Join(roots, "+"), func(t *testing.T) {
			report := ScanRoots(roots, now)
			if report.TokensTotal != single.TokensTotal {
				t.Fatalf("the same file counted twice: %d vs %d", report.TokensTotal, single.TokensTotal)
			}
			if len(report.Models) != len(single.Models) {
				t.Fatalf("model set changed: %+v vs %+v", report.Models, single.Models)
			}
		})
	}
}

// Claude 的用量行用的是本地 id（crossFile=false），而 seenLocal 是每个文件一份的
// 局部表——同一个文件被两个根扫两遍时，那张表会重建，行就被算两次。
const crossRootClaude = `{"timestamp":"2026-06-15T01:00:00.000Z","message":{"id":"msg_local","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200}}}`

func TestRepeatedRootsDoNotDoubleCountLocalIDs(t *testing.T) {
	now := int64(1781488800000)
	root := t.TempDir()
	writeLines(t, filepath.Join(root, "projects", "one.jsonl"), []string{crossRootClaude})

	single := ScanRoots([]string{root}, now)
	if single.TokensTotal == 0 {
		t.Fatalf("the fixture must carry usage: %+v", single)
	}
	for _, roots := range [][]string{
		{root, root},
		{root, filepath.Join(root, "projects")},
	} {
		report := ScanRoots(roots, now)
		if report.TokensTotal != single.TokensTotal {
			t.Fatalf("local-id usage counted twice: %d vs %d (roots %v)", report.TokensTotal, single.TokensTotal, roots)
		}
	}
}

// AddRoots 是另一条扫根路径（Collector），它有自己的去重表，规则必须与 ScanRoots 一致；
// 两条实现各自记着同一条规则，正是其中一条会被忘掉的原因。
func TestCollectorAddRootsDoesNotDoubleCount(t *testing.T) {
	now := int64(1781488800000)
	root := t.TempDir()
	writeLines(t, filepath.Join(root, "projects", "one.jsonl"), []string{crossRootClaude})

	single := func() int64 {
		collector := NewCollector(now, 24*3_600_000)
		collector.AddRoots([]string{root})
		return collector.Series().TokensAll
	}
	baseline := single()
	if baseline == 0 {
		t.Fatalf("the fixture must carry usage")
	}
	collector := NewCollector(now, 24*3_600_000)
	collector.AddRoots([]string{root, root})
	if got := collector.Series().TokensAll; got != baseline {
		t.Fatalf("the same file counted twice through AddRoots: %d vs %d", got, baseline)
	}
}
