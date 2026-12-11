package cleaner

import (
	"testing"
	"time"
)

// SUP-01 / GW-09: the sustained observation behind "持续高负载".
//
// Every case here is a way the verdict could be wrong in the operator's favour:
// reporting a process as healthy because nothing was measured, or reporting it
// as hung because one spike was counted.

func observeClock(times ...time.Time) func() time.Time {
	index := 0
	return func() time.Time {
		if index < len(times) {
			index++
			return times[index-1]
		}
		return times[len(times)-1]
	}
}

func TestObservationPlanNeverInventsAWindowOrASingleSample(t *testing.T) {
	// No declared window means no observation. One sample cannot be a verdict,
	// which is exactly what the old single-sample check printed.
	if plan := ObservationPlanFor(0, 20); plan.Samples != 1 || plan.Duration != 0 {
		t.Fatalf("undeclared window: %+v", plan)
	}
	plan := ObservationPlanFor(30*time.Second, 20)
	if plan.Samples < 2 {
		t.Fatalf("a declared window must take at least two samples: %+v", plan)
	}
	if plan.Interval <= 0 || plan.Duration != 30*time.Second || plan.CPUThreshold != 20 {
		t.Fatalf("declared window: %+v", plan)
	}
	// Bounded work: a long window must not turn into an unbounded loop.
	if plan := ObservationPlanFor(24*time.Hour, 20); plan.Samples > 60 {
		t.Fatalf("a day-long window took %d samples", plan.Samples)
	}
}

func TestHungObserverNeedsTheWholeWindow(t *testing.T) {
	// High CPU for the first half of the window is not "hung": the window has not
	// elapsed, so the only honest answer is unknown.
	start := time.Unix(1_800_000_000, 0)
	plan := ObservationPlan{Samples: 4, Interval: 10 * time.Second, Duration: time.Minute, CPUThreshold: 50}
	observer := NewHungObserver([]int{900}, plan)
	observer.Observe(start, map[int]float64{900: 99})
	observer.Observe(start.Add(10*time.Second), map[int]float64{900: 99})
	for _, verdict := range observer.Verdicts(start.Add(30 * time.Second)) {
		if verdict.Verdict != nil {
			t.Fatalf("a verdict before the window elapsed: %v", *verdict.Verdict)
		}
	}
}

func TestHungObserverUsesTheThresholdAndTheWholeFleet(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	plan := ObservationPlan{Samples: 3, Interval: 10 * time.Second, Duration: time.Minute, CPUThreshold: 50}
	observer := NewHungObserver([]int{901, 902, 903}, plan)
	// 901 stays above, 902 dips once, 903 is never above.
	observer.Observe(start, map[int]float64{901: 80, 902: 80, 903: 10})
	observer.Observe(start.Add(40*time.Second), map[int]float64{901: 80, 902: 10, 903: 10})
	observer.Observe(start.Add(70*time.Second), map[int]float64{901: 80, 902: 80, 903: 10})
	verdicts := observer.Verdicts(start.Add(70 * time.Second))
	got := map[int]*bool{}
	for _, verdict := range verdicts {
		got[verdict.PID] = verdict.Verdict
	}
	if got[901] == nil || !*got[901] {
		t.Fatalf("901 was above the whole window: %v", got[901])
	}
	if got[902] == nil || *got[902] {
		t.Fatalf("902 dipped below the threshold, so it is not continuously high: %v", got[902])
	}
	if got[903] == nil || *got[903] {
		t.Fatalf("903 was never above: %v", got[903])
	}
}

func TestHungObserverDoesNotCountAMissingReadingAsZero(t *testing.T) {
	// The sample exists but this pid was not measured in it. Feeding a zero would
	// end the run of high readings and report "it calmed down", which is a claim
	// nothing supports.
	start := time.Unix(1_800_000_000, 0)
	plan := ObservationPlan{Duration: time.Minute, CPUThreshold: 50}
	observer := NewHungObserver([]int{904}, plan)
	// Sampled every 10s, so no single step exceeds the window. The middle sample
	// simply has no reading for 904.
	for step := 0; step <= 7; step++ {
		sample := map[int]float64{904: 99}
		if step == 2 || step == 3 {
			sample = map[int]float64{}
		}
		observer.Observe(start.Add(time.Duration(step)*10*time.Second), sample)
	}
	verdict := observer.Verdicts(start.Add(70 * time.Second))[0]
	if verdict.Verdict == nil || !*verdict.Verdict {
		t.Fatalf("a missing reading must not end the high run: %+v", verdict)
	}
}

func TestHungObserverDropsTheWindowAcrossAGapAndAClockRewind(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	plan := ObservationPlan{Duration: time.Minute, CPUThreshold: 50}
	observer := NewHungObserver([]int{905}, plan)
	observer.Observe(start, map[int]float64{905: 99})
	// A whole window with no reading: the earlier samples do not describe a
	// continuous observation of anything.
	observer.Observe(start.Add(2*time.Minute), map[int]float64{905: 99})
	verdict := observer.Verdicts(start.Add(2 * time.Minute))[0]
	if verdict.Verdict != nil {
		t.Fatalf("a gap must re-anchor the window, not inherit it: %+v", verdict)
	}
	// The clock steps backwards after sleep. The old anchor would sit in the future
	// and keep the verdict silent for as long as the clock is behind it.
	rewound := NewHungObserver([]int{906}, plan)
	rewound.Observe(start, map[int]float64{906: 99})
	rewound.Observe(start.Add(-30*time.Second), map[int]float64{906: 99})
	if verdict := rewound.Verdicts(start.Add(-30 * time.Second))[0]; verdict.Verdict != nil {
		t.Fatalf("a rewound clock must re-anchor rather than inherit a future anchor: %+v", verdict)
	}
}

func TestHungReasonNamesWhichUnknownItIs(t *testing.T) {
	// "Not measured" and "not hung" are different sentences. A receipt that used
	// one for the other would read as a clean bill of health.
	unknown := HungVerdict{PID: 907}
	plan := ObservationPlan{Duration: 0}
	if reason := hungReason(unknown.Verdict, plan, 0); reason == "" {
		t.Fatal("an undeclared window needs a reason")
	}
	plan = ObservationPlan{Duration: time.Minute}
	if reason := hungReason(nil, plan, 10*time.Second); reason == "" {
		t.Fatal("an unfinished window needs a reason")
	}
	if reason := hungReason(nil, plan, 2*time.Minute); reason == "" {
		t.Fatal("an incoherent window needs a reason")
	}
	yes, no := true, false
	if reason := hungReason(&yes, plan, 2*time.Minute); reason == "" {
		t.Fatal("a positive verdict needs a reason")
	}
	if reason := hungReason(&no, plan, 2*time.Minute); reason == "" {
		t.Fatal("a negative verdict needs a reason")
	}
}
