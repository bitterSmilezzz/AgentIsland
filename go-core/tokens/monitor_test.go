package tokens

import (
	"os"
	"path/filepath"
	"testing"
)

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := ""
	for _, line := range lines {
		content += line + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScanRootsDeduplicatesAndCutsOff(t *testing.T) {
	now := int64(1781488800000)
	claudeRecent := `{"timestamp":"2026-06-15T01:00:00.000Z","message":{"id":"msg_recent","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}}`
	claudeOld := `{"timestamp":"2026-06-13T00:00:00.000Z","message":{"id":"msg_old","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}}`
	codex := `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_1","usage":{"input_tokens":1200,"cached_input_tokens":500,"output_tokens":100}}}`
	duplicate := `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_1","usage":{"input_tokens":1200,"cached_input_tokens":500,"output_tokens":100}}}`
	root := t.TempDir()
	writeLines(t, filepath.Join(root, "a", "one.jsonl"), []string{claudeRecent, claudeOld})
	writeLines(t, filepath.Join(root, "b", "two.jsonl"), []string{codex, duplicate})
	report := ScanRoots([]string{root}, now)
	if report.TokensTotal != 3300 || report.Tokens24h != 2050 || len(report.Models) != 2 {
		t.Fatalf("report: %+v", report)
	}
	if report.Models["claude-sonnet-4-20250514"].Tokens != 2500 || report.Models["unknown"].Tokens != 800 {
		t.Fatalf("models: %+v", report.Models)
	}
	if !report.CostEstimated {
		t.Fatal("cost estimate flag")
	}
}

func TestScanKeepsMostCompleteRevisionPerFile(t *testing.T) {
	now := int64(1781488800000)
	first := `{"timestamp":"2026-06-15T01:00:00.000Z","message":{"id":"msg_stream","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200}}}`
	second := `{"timestamp":"2026-06-15T01:00:01.000Z","message":{"id":"msg_stream","model":"claude-sonnet-4-20250514","usage":{"input_tokens":2000,"output_tokens":400,"cache_creation_input_tokens":50}}}`
	shared := `{"timestamp":"2026-06-15T01:00:00.000Z","message":{"id":"msg_shared","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200}}}`
	root := t.TempDir()
	writeLines(t, filepath.Join(root, "a.jsonl"), []string{first, second})
	writeLines(t, filepath.Join(root, "b.jsonl"), []string{shared})
	writeLines(t, filepath.Join(root, "c.jsonl"), []string{shared})
	report := ScanRoots([]string{root}, now)
	if report.TokensTotal != 2450+1200+1200 {
		t.Fatalf("revisions/per-file ids: %+v", report)
	}
}
