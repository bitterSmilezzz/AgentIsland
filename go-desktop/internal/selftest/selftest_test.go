package selftest

import (
	"strings"
	"testing"
)

func TestRunPasses(t *testing.T) {
	report := Run()
	if report.Failed != 0 || report.Passed != len(report.Checks) {
		t.Fatalf("selftest: %+v", report)
	}
	if len(report.Checks) < 20 {
		t.Fatalf("too few checks: %d", len(report.Checks))
	}
}

func TestTextListsChecks(t *testing.T) {
	report := Run()
	text := report.Text()
	if !strings.Contains(text, "AgentIsland selftest") || !strings.Contains(text, "✅ 全部通过") {
		t.Fatalf("text: %s", text)
	}
}
