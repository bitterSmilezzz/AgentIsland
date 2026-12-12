//go:build darwin && cgo

package main

import (
	"bytes"
	"strings"
	"testing"

	"agentisland.local/core/cleaner"
)

// SUP-01 / GW-09: one scan, both classes.
//
// The archive produced hung and orphan results from the same scan. Splitting them
// here made --observe print a sustained-load verdict with no mention of orphans,
// so a run that said 持续高负载 read as if it had also looked for orphans -- it had
// not. This asserts the behaviour, not the source text: a source-text check cannot
// see an overlay mutation, so it would pass while the split was reintroduced.

func runReport(scan procScan, roots map[string][]string, observe bool) (string, int) {
	var buffer bytes.Buffer
	observations := 0
	reportCheck(&buffer, scan, roots, observe, func() { observations++ })
	return buffer.String(), observations
}

func TestReportCheckNamesEveryOrphan(t *testing.T) {
	scan := procScan{anomalies: []cleaner.Anomaly{
		{PID: 900, AgentName: "Claude", Type: cleaner.AnomalyOrphan},
		{PID: 901, AgentName: "Codex", Type: cleaner.AnomalyOrphan},
	}}
	out, observations := runReport(scan, map[string][]string{"claude": {"x"}}, false)
	for _, want := range []string{"Claude", "900", "Codex", "901", "疑似孤儿进程"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report does not name %q:\n%s", want, out)
		}
	}
	if observations != 0 {
		t.Fatalf("the observation half ran without --observe (%d times)", observations)
	}
	if !strings.Contains(out, "单次采样未评估持续高负载") {
		t.Fatalf("a plain run must say what it did not measure:\n%s", out)
	}
}

func TestReportCheckSaysWhatAnEmptyScanMeans(t *testing.T) {
	// An empty list must say "not found", not print nothing: silence reads as
	// "the check did not run".
	out, _ := runReport(procScan{}, nil, false)
	if !strings.Contains(out, "本次扫描未发现疑似孤儿进程") {
		t.Fatalf("an empty scan must say so:\n%s", out)
	}
}

func TestReportCheckKeepsTheOrphansWhenObserving(t *testing.T) {
	// The regression: --observe must ADD the observation half, not replace the orphan
	// half. Both halves must run, and the orphan rows must still be printed.
	scan := procScan{anomalies: []cleaner.Anomaly{{PID: 902, AgentName: "Claude", Type: cleaner.AnomalyOrphan}}}
	out, observations := runReport(scan, map[string][]string{"claude": {"x"}}, true)
	if !strings.Contains(out, "902") {
		t.Fatalf("--observe dropped the orphan rows:\n%s", out)
	}
	if observations != 1 {
		t.Fatalf("the observation half ran %d times, want once", observations)
	}
}

func TestReportCheckNamesWhatWasObserved(t *testing.T) {
	// The coverage sentence must match the roots actually used, and stay in a fixed
	// order so two runs over the same machine print the same sentence.
	out, _ := runReport(procScan{}, map[string][]string{"claude": {"a"}, "codex": {"b"}}, false)
	if !strings.Contains(out, "（claude、codex）") {
		t.Fatalf("coverage list is wrong or unordered:\n%s", out)
	}
}
