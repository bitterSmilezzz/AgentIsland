//go:build darwin && cgo

package main

import (
	"testing"
	"time"

	"agentisland.local/core/cleaner"
)

// SUP-01 / GW-09: the sustained-load half of check, run without waiting.
//
// observeFrames takes the readings and the wait as parameters, so a whole
// observation window can be exercised in microseconds. Without that seam the only
// way to test it would be to sleep for the operator's configured window.
//
// The verdict compares reading stamps, so the frames have to span the declared
// window in time: six one-second intervals make a five-second window plus one.

func framesReader(frames []map[int]float64) func() (map[int]float64, time.Time) {
	index := 0
	start := time.Now()
	return func() (map[int]float64, time.Time) {
		index++
		return frames[min(index, len(frames))-1], start.Add(time.Duration(index-1) * time.Second)
	}
}

func verdictsFor(pids []int, plan cleaner.ObservationPlan, frames []map[int]float64) map[int]*bool {
	got := map[int]*bool{}
	for _, verdict := range observeFrames(pids, plan, framesReader(frames), func(time.Duration) {}) {
		got[verdict.PID] = verdict.Verdict
	}
	return got
}

func TestObserveFramesJudgesASustainedWindow(t *testing.T) {
	plan := cleaner.ObservationPlan{Samples: 7, Interval: time.Second, Duration: 5 * time.Second, CPUThreshold: 50}
	// Continuously high for the whole window; an unmeasured pid stays unknown
	// alongside it, so one run proves both answers.
	high := []map[int]float64{
		{930: 90}, {930: 90}, {930: 90}, {930: 90}, {930: 90}, {930: 90}, {930: 90},
	}
	got := verdictsFor([]int{930, 931}, plan, high)
	if got[930] == nil || !*got[930] {
		t.Fatalf("a process above the threshold for the whole window is hung: %v", got[930])
	}
	if got[931] != nil {
		t.Fatalf("an unmeasured pid must stay unknown: %v", *got[931])
	}

	// One dip resets the run: "continuously high" is not "mostly high".
	dipped := []map[int]float64{
		{930: 90}, {930: 90}, {930: 90}, {930: 90}, {930: 10}, {930: 90}, {930: 90},
	}
	if got := verdictsFor([]int{930}, plan, dipped); got[930] == nil || *got[930] {
		t.Fatalf("one dip means not continuously high: %v", got[930])
	}
}

func TestObserveFramesNeedsTheWholeWindow(t *testing.T) {
	// A window that ends before the configured duration cannot produce a verdict,
	// no matter how high the readings were.
	plan := cleaner.ObservationPlan{Samples: 2, Interval: time.Millisecond, Duration: time.Hour, CPUThreshold: 50}
	verdicts := observeFrames([]int{932}, plan, func() (map[int]float64, time.Time) {
		return map[int]float64{932: 99}, time.Now()
	}, func(time.Duration) {})
	if verdicts[0].Verdict != nil {
		t.Fatalf("a half-observed hour must stay unknown: %+v", verdicts[0])
	}
	if verdicts[0].Reason == "" {
		t.Fatal("an unknown verdict needs a reason")
	}
}

func TestObserveFramesNeverInventsAWindow(t *testing.T) {
	// No declared window: one reading, and the answer is not a verdict. A zero
	// duration that fell through the rule would report "not hung" immediately.
	plan := cleaner.ObservationPlanFor(0, 50)
	calls := 0
	verdicts := observeFrames([]int{933}, plan, func() (map[int]float64, time.Time) {
		calls++
		return map[int]float64{933: 99}, time.Now()
	}, func(time.Duration) {})
	if calls != 1 {
		t.Fatalf("an undeclared window took %d readings, want 1", calls)
	}
	if verdicts[0].Verdict != nil {
		t.Fatalf("an undeclared window must not produce a verdict: %+v", verdicts[0])
	}
}
