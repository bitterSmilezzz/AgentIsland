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
