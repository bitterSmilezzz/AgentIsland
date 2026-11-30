package engine

import (
	"testing"
	"time"
)

const testDuration = 5 * time.Minute

// TestOneHighReadingIsNotAVerdict pins the first rule: a single spike is never
// "hung". Before the window is old enough the answer is unknown, not false and
// not true — one sample cannot speak for five minutes.
func TestOneHighReadingIsNotAVerdict(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	observation.Observe(start, 95.0, 70.0, testDuration)
	if verdict := observation.Verdict(start, testDuration); verdict != nil {
		t.Fatalf("one reading must stay unknown, got %v", *verdict)
	}
	// Half the window later it is still unknown: nothing has been sustained.
	mid := start.Add(testDuration / 2)
	observation.Observe(mid, 95.0, 70.0, testDuration)
	if verdict := observation.Verdict(mid, testDuration); verdict != nil {
		t.Fatalf("half a window must stay unknown, got %v", *verdict)
	}
}

// TestSustainedHighCpuBecomesHung pins the positive verdict: high readings held
// for the whole window, then the answer is true.
func TestSustainedHighCpuBecomesHung(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for offset := time.Duration(0); offset <= testDuration; offset += 30 * time.Second {
		observation.Observe(start.Add(offset), 92.0, 70.0, testDuration)
	}
	verdict := observation.Verdict(start.Add(testDuration), testDuration)
	if verdict == nil {
		t.Fatal("a full window of high readings must decide")
	}
	if !*verdict {
		t.Fatal("sustained high CPU must read as hung")
	}
}

// TestOneLowReadingEndsTheRun pins the continuity rule: hung means continuously
// high. A window that was mostly high but dipped below the threshold is not hung,
// because the process did work in between.
func TestOneLowReadingEndsTheRun(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for offset := time.Duration(0); offset <= testDuration; offset += 30 * time.Second {
		cpu := 92.0
		if offset == 2*time.Minute {
			cpu = 10.0
		}
		observation.Observe(start.Add(offset), cpu, 70.0, testDuration)
	}
	verdict := observation.Verdict(start.Add(testDuration), testDuration)
	if verdict == nil || *verdict {
		t.Fatalf("a dip means the run restarted, so not hung: %v", verdict)
	}
}

// TestGapStartsANewWindow pins the rule this build adds that the archived
// implementation did not have: observations separated by a whole duration are not
// one continuous observation. Carrying the old start forward would turn
// "observed two hours ago" into "observed for two hours" — the same mistake as
// reporting an unmeasured value as a measured zero.
func TestGapStartsANewWindow(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	observation.Observe(start, 95.0, 70.0, testDuration)
	// The next reading arrives two windows later, so nothing was observed in
	// between. Without the gap rule this fresh reading would inherit a start
	// instant two windows old and be decided as hung immediately.
	later := start.Add(2 * testDuration)
	observation.Observe(later, 95.0, 70.0, testDuration)
	if verdict := observation.Verdict(later, testDuration); verdict != nil {
		t.Fatalf("a gap must reset the window, got %v", *verdict)
	}
}

// TestResetForgetsTheWindow pins the process lifecycle: a stopped agent keeps no
// observation, or a restart would inherit the previous run high-CPU stretch.
func TestResetForgetsTheWindow(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	observation.Observe(start, 95.0, 70.0, testDuration)
	observation.Reset()
	if verdict := observation.Verdict(start.Add(testDuration), testDuration); verdict != nil {
		t.Fatalf("a reset observation must decide nothing: %v", *verdict)
	}
}

// TestThresholdIsInclusive pins the reading convention: the setting says "at or
// above", so exactly at the threshold counts as high. An exclusive reading would
// make a machine pinned at exactly 70 percent invisible.
func TestThresholdIsInclusive(t *testing.T) {
	var observation SustainedObservation
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for offset := time.Duration(0); offset <= testDuration; offset += 30 * time.Second {
		observation.Observe(start.Add(offset), 70.0, 70.0, testDuration)
	}
	verdict := observation.Verdict(start.Add(testDuration), testDuration)
	if verdict == nil || !*verdict {
		t.Fatalf("a reading at the threshold is high: %v", verdict)
	}
}
