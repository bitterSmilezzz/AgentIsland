//go:build darwin && cgo

package main

import (
	"strings"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/cleaner"
)

// SUP-01 / GW-09: clean's selection rules. These are the decisions that sit
// between "an anomaly exists" and "a signal is sent", so each case is a way the
// wrong process could be selected.

func cleanAnomaly(pid int, kind cleaner.AnomalyType) cleaner.Anomaly {
	return cleaner.Anomaly{PID: pid, PPID: 1, ProfileID: "claude", AgentName: "Claude", CommandPath: "/usr/local/bin/claude", Type: kind}
}

func TestSelectAnomaliesExcludesOrphansFromABatchRun(t *testing.T) {
	// A batch run has no named target, so it may only take what it can justify
	// without one. An orphan is exactly what it cannot: ppid==1 cannot tell a
	// leftover from a service launchd keeps alive.
	anomalies := []cleaner.Anomaly{cleanAnomaly(700, cleaner.AnomalyHung), cleanAnomaly(701, cleaner.AnomalyOrphan)}
	selected, err := selectAnomalies(anomalies, nil)
	if err != nil {
		t.Fatalf("batch selection: %v", err)
	}
	if len(selected) != 1 || selected[0].PID != 700 {
		t.Fatalf("batch selection = %+v, want only the non-orphan", selected)
	}
	// Naming the orphan explicitly is the only way it becomes a candidate.
	named, err := selectAnomalies(anomalies, []string{"701"})
	if err != nil {
		t.Fatalf("named selection: %v", err)
	}
	if len(named) != 1 || named[0].PID != 701 {
		t.Fatalf("named selection = %+v, want the named orphan", named)
	}
}

func TestCleanNeverSignalsInPreviewOrWithNoTargets(t *testing.T) {
	// -n is the only thing standing between a preview and a kill, so it is pinned
	// as its own decision rather than implied by the output text.
	steps := []cleaner.KillStep{{PID: 704, Action: cleaner.PlanSignal}}
	if cleanShouldSignal(true, steps) {
		t.Fatal("a preview must never signal")
	}
	if cleanShouldSignal(false, nil) {
		t.Fatal("a run with nothing to signal must never signal")
	}
	if !cleanShouldSignal(false, steps) {
		t.Fatal("a real run with a target must be allowed to signal")
	}
}

func TestSelectAnomaliesAcceptsPidProfileAndType(t *testing.T) {
	anomalies := []cleaner.Anomaly{cleanAnomaly(702, cleaner.AnomalyOrphan)}
	for _, target := range []string{"702", "claude", "CLAUDE", " 702 ", "孤儿进程"} {
		selected, err := selectAnomalies(anomalies, []string{target})
		if err != nil || len(selected) != 1 {
			t.Fatalf("target %q selected %+v err=%v", target, selected, err)
		}
	}
}

func TestSelectAnomaliesRefusesAnUnmatchedTarget(t *testing.T) {
	// Doing nothing silently would read as "there was nothing to do", which is a
	// different statement from "your target matched nothing".
	anomalies := []cleaner.Anomaly{cleanAnomaly(703, cleaner.AnomalyOrphan)}
	selected, err := selectAnomalies(anomalies, []string{"nope"})
	if err == nil || !strings.Contains(err.Error(), "没有匹配的可清理目标") {
		t.Fatalf("unmatched target: selected=%+v err=%v", selected, err)
	}
	if selected != nil {
		t.Fatalf("an unmatched target must not fall back to a batch run: %+v", selected)
	}
}

func TestScanProcessesKeepsTheTableItDerivedTheAnomaliesFrom(t *testing.T) {
	// clean re-checks identity against a fresh table, but it plans descendants from
	// the scan table. If the scan did not record its own table, the plan would have
	// nothing to walk and every child would silently disappear from the preview.
	now := time.Unix(1_800_000_000, 0)
	samples := []processSample{
		{pid: 810, ppid: 1, name: "claude", path: "/fixture/bin/claude"},
		{pid: 811, ppid: 810, name: "helper", path: "/fixture/bin/helper"},
	}
	roots := map[string][]string{"claude": {t.TempDir()}}
	scan := scanProcesses(samples, agents.BuiltinProfiles(), roots, now, func(int) []string { return nil })
	if len(scan.table) != 2 {
		t.Fatalf("scan table = %+v, want both samples", scan.table)
	}
	if scan.memory[811] != samples[1].memory {
		t.Fatalf("memory reading for 811 missing: %+v", scan.memory)
	}
	if len(scan.anomalies) != 1 || scan.anomalies[0].PID != 810 {
		t.Fatalf("anomalies = %+v, want the silent orphan only", scan.anomalies)
	}
}

func TestActivityOfLeavesProfilesWithoutRootsUnknown(t *testing.T) {
	// No roots means no observation, which must never be read as "inactive".
	got := activityOf(map[string][]string{"claude": nil}, time.Unix(1_800_000_000, 0))
	if got["claude"] != cleaner.ActivityUnknown {
		t.Fatalf("activity = %v, want unknown", got["claude"])
	}
}
