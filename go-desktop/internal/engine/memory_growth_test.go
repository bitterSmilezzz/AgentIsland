package engine

import (
	"strings"
	"testing"
	"time"
)

const (
	gi = 1 << 30
	mi = 1 << 20
)

// sampleEvery feeds the window the way a resident sampler does: one reading per
// step, each well inside growthMaxGap, so the gap rule never discards the
// baseline. Jumping a whole window in one step would trip that rule.
func sampleEvery(window *MemoryGrowthWindow, base time.Time, steps int, stride time.Duration, rss func(step int) uint64) MemoryGrowthEvidence {
	var got MemoryGrowthEvidence
	for step := 0; step <= steps; step++ {
		got = window.Observe(1, rss(step), base.Add(time.Duration(step)*stride))
	}
	return got
}

// TestMemoryGrowthNeedsTwoWindows pins "one reading is not a trend": a fresh
// window, and a window that has not spanned the comparison period, both decline.
func TestMemoryGrowthNeedsTwoWindows(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	if got := window.Observe(1, 3*gi, base); got.Growing {
		t.Fatalf("a single reading is not a trend: %+v", got)
	}
	// Eight seconds of history does not span a five-minute comparison.
	if got := window.Observe(1, 4*gi, base.Add(8*time.Second)); got.Growing || got.WindowSeconds >= 300 {
		t.Fatalf("insufficient history must not conclude: %+v", got)
	}
}

// TestMemoryGrowthReportsSustainedIncrease is the positive case from the
// CONTEXT rule: >=2GiB now, >=512MiB and >=25% growth across a five-minute
// comparison, with no large drop inside it.
func TestMemoryGrowthReportsSustainedIncrease(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	got := sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		return uint64(2*gi) + uint64(step)*128*mi
	})
	if !got.Growing {
		t.Fatalf("2GiB growing 128MiB every 30s for ten minutes is sustained growth: %+v", got)
	}
	if got.DeltaBytes < 512*mi {
		t.Fatalf("the evidence must carry the growth: %+v", got)
	}
	if got.Kind != MemoryGrowthKind {
		t.Fatalf("the evidence must carry its kind for structured consumers: %+v", got)
	}
	if !strings.Contains(got.Text, "当前占用") || !strings.Contains(got.Text, "增长") {
		t.Fatalf("the text must state duration, growth and current reading: %q", got.Text)
	}
	if !strings.Contains(got.Text, "不证明泄漏") {
		t.Fatalf("growth must never be reported as a leak: %q", got.Text)
	}
}

// TestMemoryGrowthIgnoresAStablePlateau pins ADR 0019's whole point: a steady
// high RSS is normal for desktop agents and must not be called a leak.
func TestMemoryGrowthIgnoresAStablePlateau(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	got := sampleEvery(window, base, 40, 30*time.Second, func(int) uint64 { return 4 * gi })
	if got.Growing {
		t.Fatalf("a stable 4GiB plateau is not growth: %+v", got)
	}
}

// TestMemoryGrowthBelowFloorDeclines pins the floor: growth under 2GiB makes no
// claim, because the rule is about large resident agents.
func TestMemoryGrowthBelowFloorDeclines(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	got := sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		return uint64(600*mi) + uint64(step)*64*mi
	})
	if got.Growing {
		t.Fatalf("growth below 2GiB must not be flagged: %+v", got)
	}
}

// TestMemoryGrowthRequiresTheProportionToo pins the 25% arm of the rule.
//
// Growth that clears the byte floor but stays under a quarter of the baseline
// is not sustained growth. The comparison needs a reading at least one window
// older than the latest, so the series is anchored with in-gap samples spread
// across five minutes rather than two readings 60 seconds apart.
func TestMemoryGrowthRequiresTheProportionToo(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	const baseline = uint64(4 * gi)
	// Fill 0..5m+ in 30s steps at the baseline, then add the growth at the end.
	feed := func(grown uint64) MemoryGrowthEvidence {
		window := &MemoryGrowthWindow{}
		for step := 0; step < 11; step++ {
			window.Observe(1, baseline, base.Add(time.Duration(step)*30*time.Second))
		}
		return window.Observe(1, baseline+grown, base.Add(11*30*time.Second))
	}
	if got := feed(600 * mi); got.Growing {
		t.Fatalf("600MiB over 4GiB is under a quarter and must not be flagged: %+v", got)
	}
	// A jump that does clear a quarter is still reported, so the case above
	// fails for the ratio and not for something unrelated.
	if got := feed(1500 * mi); !got.Growing {
		t.Fatalf("1500MiB over 4GiB clears a quarter and must be flagged: %+v", got)
	}
}

// TestMemoryGrowthDiscardsBaselineOnPidChange pins the lifecycle rule: a restart
// cannot inherit the old working set's baseline.
func TestMemoryGrowthDiscardsBaselineOnPidChange(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		return uint64(2*gi) + uint64(step)*128*mi
	})
	// A new pid, much larger, one step later. Without the reset the old
	// baseline would make this read as growth.
	got := window.Observe(2, 6*gi, base.Add(21*30*time.Second))
	if got.Growing {
		t.Fatalf("a new pid starts a new window: %+v", got)
	}
}

// TestMemoryGrowthDiscardsBaselineOnSamplingGap pins the other reset: an
// unobserved interval cannot be described as growth.
func TestMemoryGrowthDiscardsBaselineOnSamplingGap(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		return uint64(2*gi) + uint64(step)*128*mi
	})
	got := window.Observe(1, 8*gi, base.Add(21*30*time.Second+time.Minute))
	if got.Growing {
		t.Fatalf("a gap longer than the tolerance starts a new window: %+v", got)
	}
}

// TestMemoryGrowthRejectsAWobble pins the drop tolerance: growth followed by a
// large fall inside the compared stretch is a wobble, not a trend.
func TestMemoryGrowthRejectsAWobble(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	got := sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		if step%2 == 1 {
			return uint64(5 * gi)
		}
		return uint64(2 * gi)
	})
	if got.Growing {
		t.Fatalf("a series that falls back by more than the tolerance is a wobble: %+v", got)
	}
}

// TestMemoryGrowthReportsNoGrowthWhenFlatAfterFloor pins that being above the
// floor alone never produces evidence: the floor is a gate, not a verdict.
func TestMemoryGrowthReportsNoGrowthWhenFlatAfterFloor(t *testing.T) {
	base := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	window := &MemoryGrowthWindow{}
	got := sampleEvery(window, base, 20, 30*time.Second, func(step int) uint64 {
		return uint64(3*gi) + uint64(step%2)*uint64(64*mi)
	})
	if got.Growing {
		t.Fatalf("alternating by 64MiB is far under the minimum delta: %+v", got)
	}
}
