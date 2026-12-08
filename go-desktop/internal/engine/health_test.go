package engine

import (
	"strings"
	"testing"
	"time"
)

func cpu(value float64) *float64 { return &value }

func TestIsHungNeedsSustainedObservation(t *testing.T) {
	duration := 5 * time.Minute
	now := time.Now()
	if value := IsHung(nil, nil, now, duration); value != nil {
		t.Fatalf("no observation: %v", value)
	}
	start := now.Add(-time.Minute)
	if value := IsHung(&start, &start, now, duration); value != nil {
		t.Fatalf("short window: %v", value)
	}
	long := now.Add(-10 * time.Minute)
	if value := IsHung(&long, nil, now, duration); value == nil || *value {
		t.Fatalf("no high cpu: %v", value)
	}
	if value := IsHung(&long, &long, now, duration); value == nil || !*value {
		t.Fatalf("sustained high cpu: %v", value)
	}
}

func TestHealthMatchesRustRules(t *testing.T) {
	idle := EvaluateHealth(false, nil, nil, "")
	if idle.Score != 100 || idle.Grade != "healthy" || idle.Summary != "未运行（待机休眠）" {
		t.Fatalf("idle: %+v", idle)
	}
	unknown := EvaluateHealth(true, nil, cpu(0), "")
	if unknown.Score != 100 || unknown.Grade != "partial" || unknown.GradeLabel != "观测不全" || !strings.Contains(unknown.Summary, "死锁/僵卡") {
		t.Fatalf("unknown: %+v", unknown)
	}
	high := EvaluateHealth(true, nil, cpu(85), "")
	if high.Score != 75 || high.Grade != "attention" || high.Issues[0] != "CPU 持续占用高达 85.0%" {
		t.Fatalf("high: %+v", high)
	}
	medium := EvaluateHealth(true, nil, cpu(55), "")
	if medium.Score != 90 || medium.Grade != "partial" || !strings.Contains(medium.Issues[0], "55.0") {
		t.Fatalf("medium: %+v", medium)
	}
	unmeasured := EvaluateHealth(true, nil, nil, "")
	if unmeasured.Score != 100 || !strings.Contains(unmeasured.Summary, "CPU 持续负荷") {
		t.Fatalf("unmeasured: %+v", unmeasured)
	}
}

// TestHealthScoresSustainedGrowthButNotSteadyUsage pins the split ADR 0019 exists
// for: a sustained increase earns a small deduction and a look-at-it suggestion,
// while a steady high resident set earns nothing at all.
func TestHealthScoresSustainedGrowthButNotSteadyUsage(t *testing.T) {
	cpu := 10.0
	hung := false
	flat := EvaluateHealthWithGrowth(true, &hung, &cpu, "4.0G", MemoryGrowthEvidence{})
	if flat.Score != 100 {
		t.Fatalf("a steady 4GiB resident set must not cost score: %+v", flat)
	}
	growing := MemoryGrowthEvidence{Kind: MemoryGrowthKind, Growing: true, DeltaBytes: 1024 * mi,
		CurrentBytes: 4 * gi, WindowSeconds: 600, Text: "十分钟内增长 1 GiB，当前占用 4 GiB。这是资源趋势提醒，不证明泄漏"}
	scored := EvaluateHealthWithGrowth(true, &hung, &cpu, "4.0G", growing)
	if scored.Score != 90 {
		t.Fatalf("one notch off for a trend: %+v", scored)
	}
	found := false
	for _, issue := range scored.Issues {
		if strings.Contains(issue, "不证明泄漏") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the growth evidence must reach the issue list verbatim: %+v", scored.Issues)
	}
	// A trend alone must never be critical: it proves growth, not a fault.
	if scored.Grade == "critical" {
		t.Fatalf("growth alone must not read as critical: %+v", scored)
	}
}

// SUP-04 asks that CPU, RSS growth and the hung verdict stay separate pieces of
// evidence. The steady and growing cases above feed only one dimension each, so
// nothing yet proved they survive together: a scoring path that picked a
// winner — say, reporting the hung verdict and dropping the CPU line — would
// still pass every test above. A user reading "疑似卡死" and nothing else cannot
// tell a busy agent from a stuck one.
func TestHealthKeepsCPUAndMemoryEvidenceApart(t *testing.T) {
	hung := true
	highCPU := 92.0
	growing := MemoryGrowthEvidence{Kind: MemoryGrowthKind, Growing: true, DeltaBytes: 2 * gi,
		CurrentBytes: 6 * gi, WindowSeconds: 600, Text: "十分钟内增长 2 GiB，当前占用 6 GiB。这是资源趋势提醒，不证明泄漏"}
	both := EvaluateHealthWithGrowth(true, &hung, &highCPU, "6.0G", growing)
	if len(both.Issues) != 3 {
		t.Fatalf("three independent readings must stay three issues, got %d: %+v", len(both.Issues), both.Issues)
	}
	/* Each reading must be findable by its own wording, so a rewrite that
	 * collapses them into one sentence cannot pass by length alone. */
	if !strings.Contains(both.Issues[0], "卡死") {
		t.Fatalf("the hung verdict must stay first and named: %+v", both.Issues)
	}
	if !strings.Contains(both.Issues[1], "92.0") {
		t.Fatalf("the CPU reading must survive alongside the hung verdict: %+v", both.Issues)
	}
	if !strings.Contains(both.Issues[2], "不证明泄漏") {
		t.Fatalf("the growth evidence must keep its own caveat: %+v", both.Issues)
	}
	if strings.Contains(both.Issues[2], "卡死") || strings.Contains(both.Issues[1], "增长") {
		t.Fatalf("one reading must not absorb another: %+v", both.Issues)
	}
	/* CPU alone must not turn a memory trend into a fault, and the trend must
	 * not be what makes the CPU line appear. */
	cpuOnly := EvaluateHealthWithGrowth(true, &hung, &highCPU, "6.0G", MemoryGrowthEvidence{})
	if len(cpuOnly.Issues) != 2 || strings.Contains(strings.Join(cpuOnly.Issues, " "), "不证明泄漏") {
		t.Fatalf("without a trend there is no growth evidence: %+v", cpuOnly.Issues)
	}
	memoryOnly := EvaluateHealthWithGrowth(true, &hung, cpu(3), "6.0G", growing)
	if len(memoryOnly.Issues) != 2 || strings.Contains(strings.Join(memoryOnly.Issues, " "), "92.0") {
		t.Fatalf("a quiet CPU must not inherit the high-CPU line: %+v", memoryOnly.Issues)
	}
}