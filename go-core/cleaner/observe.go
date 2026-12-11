package cleaner

import "time"

// SUP-01 / GW-09: turning repeated samples into a hung verdict.
//
// A single sample cannot answer "is this process stuck". The archive's check
// command sampled once and therefore printed "not enough continuous observation"
// almost always -- an honest answer, but not the question an operator asks.
// This file is the missing half: sample repeatedly over a declared window and
// decide whether the process was continuously above the threshold.
//
// The rule is written here rather than borrowed from the desktop engine because
// go-core must not depend on go-desktop (two modules, one direction). To keep the
// two from drifting, the desktop side has a case that runs the same reading
// sequence through both and compares the verdicts; see
// go-desktop/internal/engine/hung_parity_test.go.
//
// Both the window and the CPU threshold come from settings. Nothing here invents
// a threshold: an undeclared duration means "do not observe", and the answer is
// unknown rather than a confident no.

// ObservationPlan is how long and how often to sample.
type ObservationPlan struct {
	// Samples is how many readings to take. One reading cannot produce a verdict.
	Samples  int
	Interval time.Duration
	// Duration is the sustained-observation window from settings.
	Duration time.Duration
	// CPUThreshold is the per-sample CPU floor from settings.
	CPUThreshold float64
}

// ObservationPlanFor derives the sampling schedule from a sustained window.
//
// The schedule is deliberately coarse: one reading per tenth of the window, at
// most 60 readings. Sampling every second for a five-minute window would spend
// the window doing nothing but reading a process table; sampling too rarely could
// not distinguish "high the whole time" from "high once".
func ObservationPlanFor(window time.Duration, cpuThreshold float64) ObservationPlan {
	if window <= 0 {
		return ObservationPlan{Samples: 1, CPUThreshold: cpuThreshold}
	}
	interval := window / 10
	if interval < 200*time.Millisecond {
		interval = 200 * time.Millisecond
	}
	samples := int(window/interval) + 1
	if samples > 60 {
		samples = 60
	}
	if samples < 2 {
		samples = 2
	}
	return ObservationPlan{Samples: samples, Interval: interval, Duration: window, CPUThreshold: cpuThreshold}
}

// observation is the state behind one pid's three-state verdict. Its rules are
// the engine's, copied because of the module direction, and pinned against the
// engine by the parity case named above:
//
//   - a reading exactly at the threshold counts as high ("at or above");
//   - a reading below it ends the run of high readings;
//   - a gap longer than one window, or a clock that went backwards, drops the
//     window and re-anchors at the reading being handled. The backward case is
//     not theoretical: now.Sub(last) is negative then, and a rule that only
//     compares "> duration" would keep an anchor from the future.
type observation struct {
	observedSince *time.Time
	highSince     *time.Time
	lastObserved  *time.Time
}

func (o *observation) observe(now time.Time, cpu, threshold float64, duration time.Duration) {
	if o.lastObserved != nil && duration > 0 {
		if gap := now.Sub(*o.lastObserved); gap > duration || gap < 0 {
			o.observedSince = nil
			o.highSince = nil
		}
	}
	if o.observedSince == nil {
		started := now
		o.observedSince = &started
	}
	if cpu >= threshold {
		if o.highSince == nil {
			high := now
			o.highSince = &high
		}
	} else {
		o.highSince = nil
	}
	stamped := now
	o.lastObserved = &stamped
}

func (o *observation) verdict(now time.Time, duration time.Duration) *bool {
	if duration <= 0 {
		// No declared window: there is no length of observation that would be
		// "the whole window", so no verdict can be formed. A zero duration that
		// fell through would report "not hung" the instant it was asked.
		return nil
	}
	if o.observedSince == nil || o.lastObserved == nil {
		return nil
	}
	// The window is measured against the last reading, not the caller's clock: a
	// pid that was not measured in the current sample is still observed (the
	// previous reading exists), and treating that as "a gap" would report
	// "observation ended" for a process nobody stopped watching. The gap rule
	// lives in observe(), which only runs when a reading actually arrives.
	//
	// The caller's clock is consulted only to refuse an anchor that lies in the
	// future: a rewound clock makes that difference negative, and a rule that
	// compared it with "< duration" alone would report "not hung" for a window it
	// never actually saw.
	observed := o.lastObserved.Sub(*o.observedSince)
	if observed < 0 || now.Sub(*o.observedSince) < 0 {
		return nil
	}
	if observed < duration {
		return nil
	}
	value := false
	if o.highSince != nil && o.lastObserved.Sub(*o.highSince) >= duration {
		value = true
	}
	return &value
}

// HungVerdict is the three-state answer for one process.
type HungVerdict struct {
	PID int
	// Verdict is nil when the window was not observed long enough. It is never
	// false by default: "not measured" is not "not hung".
	Verdict *bool
	// Reason is the operator-facing line, and it names which state this is.
	Reason string
}

// HungObserver accumulates readings over a window.
type HungObserver struct {
	plan         ObservationPlan
	observations map[int]*observation
	started      time.Time
	startedOK    bool
}

// NewHungObserver starts an observation for the listed pids.
func NewHungObserver(pids []int, plan ObservationPlan) *HungObserver {
	observer := &HungObserver{plan: plan, observations: make(map[int]*observation, len(pids))}
	for _, pid := range pids {
		observer.observations[pid] = &observation{}
	}
	return observer
}

// Observe records one sample. A pid missing from the sample means that reading
// was unavailable, and it is skipped rather than fed a zero: a zero would end a
// run of high readings and turn "we could not measure" into "it calmed down".
func (h *HungObserver) Observe(now time.Time, sample map[int]float64) {
	if !h.startedOK {
		h.started, h.startedOK = now, true
	}
	for pid, state := range h.observations {
		if cpu, ok := sample[pid]; ok {
			state.observe(now, cpu, h.plan.CPUThreshold, h.plan.Duration)
		}
	}
}

// Verdicts answers for every pid the observer was started with, in that order.
func (h *HungObserver) Verdicts(now time.Time) []HungVerdict {
	observed := time.Duration(0)
	if h.startedOK {
		observed = now.Sub(h.started)
	}
	var out []HungVerdict
	for _, pid := range h.pids() {
		verdict := h.observations[pid].verdict(now, h.plan.Duration)
		out = append(out, HungVerdict{PID: pid, Verdict: verdict, Reason: hungReason(verdict, h.plan, observed)})
	}
	return out
}

func (h *HungObserver) pids() []int {
	pids := make([]int, 0, len(h.observations))
	for pid := range h.observations {
		pids = append(pids, pid)
	}
	// Fixed order so two runs over the same readings describe the same rows.
	for left := 0; left < len(pids); left++ {
		for right := left + 1; right < len(pids); right++ {
			if pids[right] < pids[left] {
				pids[left], pids[right] = pids[right], pids[left]
			}
		}
	}
	return pids
}

func hungReason(verdict *bool, plan ObservationPlan, observed time.Duration) string {
	switch {
	case plan.Duration <= 0:
		return "未声明持续观测窗口，本轮不判持续高负载"
	case observed < plan.Duration:
		return "观测窗口未满，本轮不判持续高负载（「没测」不等于「没卡死」）"
	case verdict == nil:
		return "缺读数或观测不连贯，本轮不判持续高负载"
	case *verdict:
		return "持续高负载：整个观测窗口内一直高于阈值"
	default:
		return "非持续高负载：窗口内出现过低于阈值的读数"
	}
}
