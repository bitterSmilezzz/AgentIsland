package main

import (
	"testing"
	"time"

	"agentisland.local/core/duration"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/desktop/internal/engine"
)

// The work span is the clock behind "this task took N minutes". It starts when
// the agent is seen working and closes when its signal stops, so a silence
// longer than a sample interval is not a break: the sampler simply did not look.
// Counting that silence as work inflates every duration report — the same
// mistake as reporting an unmeasured value as a measured zero.
//
// Two readings are needed because the two branches guard different halves: a
// completion straight after the silence, and ordinary work seen again after it
// before the completion arrives.
func TestTaskActivityGapIsNotCountedAsWork(t *testing.T) {
	const fingerprint = "fp-gap"
	activity := taskActivity{spans: map[string]workSpan{}, durations: duration.NewTracker()}
	base := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	snapshot := engine.Snapshot{ID: "codex", Name: "Codex"}
	working := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalActive, Fingerprint: fingerprint}}
	completedSignal := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalCompleted, Fingerprint: fingerprint}}
	process := processSample{pid: 42, start: 7}

	activity.observe(&snapshot, process, working, false, base, 5)
	activity.observe(&snapshot, process, working, false, base.Add(2*time.Second), 5)
	/* Then the sampler stops for an hour — a sleep, a paused loop, a blocked
	 * read. The next reading is a completion, and the span must not claim that
	 * hour as work. */
	activity.observe(&snapshot, process, completedSignal, true, base.Add(time.Hour), 5)
	stats := activity.stats("codex", base.Add(time.Hour))
	if stats.TotalWorkTime > 60 {
		t.Fatalf("the silence before a completion was counted as work: %.0f seconds recorded", stats.TotalWorkTime)
	}
}

func TestTaskActivityGapRestartsTheSpanOnTheNextWorkingReading(t *testing.T) {
	const fingerprint = "fp-restart"
	activity := taskActivity{spans: map[string]workSpan{}, durations: duration.NewTracker()}
	base := time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC)
	snapshot := engine.Snapshot{ID: "codex", Name: "Codex"}
	working := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalActive, Fingerprint: fingerprint}}
	completedSignal := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalCompleted, Fingerprint: fingerprint}}
	process := processSample{pid: 91, start: 3}

	activity.observe(&snapshot, process, working, false, base, 5)
	// An hour of silence, then work is seen again.
	activity.observe(&snapshot, process, working, false, base.Add(time.Hour), 5)
	// Two seconds later the task reports completion.
	activity.observe(&snapshot, process, completedSignal, true, base.Add(time.Hour+2*time.Second), 5)
	stats := activity.stats("codex", base.Add(time.Hour+3*time.Second))
	if stats.TotalWorkTime > 60 {
		t.Fatalf("the span before the silence survived the restart: %.0f seconds recorded", stats.TotalWorkTime)
	}
}
