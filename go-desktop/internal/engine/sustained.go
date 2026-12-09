package engine

import "time"

// SustainedObservation is the state behind the three-state hung verdict.
//
// IsHung is a pure rule: given when observation started and when high CPU started,
// it answers yes, no, or "not yet". Something has to hold those two instants, and
// that is this type. Without it every caller passes nil and the verdict is
// permanently unknown, which is what this build shipped before.
//
// Three rules make the answer honest:
//
//   - A single reading is never a verdict. The answer stays unknown until the
//     observation window is old enough, so one spike cannot become "hung".
//   - A reading below the threshold ends the run of high readings. Hung means
//     continuously high, not mostly high.
//   - An observation gap starts a new window. If no reading arrived for a whole
//     duration, the earlier readings are not a continuous observation of anything.
//     Carrying the old start instant forward would turn "observed two hours ago"
//     into "observed for two hours" — the same mistake as reporting an
//     unmeasured value as a measured zero.
type SustainedObservation struct {
	// observedSince is when this continuous observation window began.
	observedSince *time.Time
	// highSince is when the current run of high-CPU readings began.
	highSince *time.Time
	// lastObserved is the newest reading. The gap rule reads it, not
	// observedSince: "no reading for a whole duration" is measured between
	// consecutive readings, and the window start says nothing about the last one.
	lastObserved *time.Time
}

// Observe records one reading at now.
//
// A reading exactly at the threshold counts as high: the setting says "at or
// above". A non-positive duration means no ceiling is declared, so the gap rule
// is skipped rather than treating every reading as a new window.
func (s *SustainedObservation) Observe(now time.Time, cpu, threshold float64, duration time.Duration) {
	// Two different reasons to drop the window, both of them "the clock stopped
	// being a straight line":
	//
	//   - a gap longer than one window (the sampler was asleep or blocked);
	//   - the clock went backwards (system sleep adjusting the wall clock, or the
	//     user changing the time).
	//
	// The second case is not theoretical: now.Sub(last) is negative then, so a
	// rule that only compares "> duration" keeps an anchor from the future and
	// IsHung stays silent for as long as the clock is behind it. The window is
	// re-anchored at the reading we are handling right now, which is what the
	// archived Rust implementation did (clock_rewind_reanchors_hold_...).
	if s.lastObserved != nil && duration > 0 {
		if gap := now.Sub(*s.lastObserved); gap > duration || gap < 0 {
			s.observedSince = nil
			s.highSince = nil
		}
	}
	if s.observedSince == nil {
		started := now
		s.observedSince = &started
	}
	if cpu >= threshold {
		if s.highSince == nil {
			high := now
			s.highSince = &high
		}
	} else {
		s.highSince = nil
	}
	stamped := now
	s.lastObserved = &stamped
}

// Reset drops the window, for a process that stopped or was replaced.
func (s *SustainedObservation) Reset() {
	s.observedSince = nil
	s.highSince = nil
	s.lastObserved = nil
}

// Verdict applies the pure rule to the state this type holds.
func (s *SustainedObservation) Verdict(now time.Time, duration time.Duration) *bool {
	return IsHung(s.observedSince, s.highSince, now, duration)
}
