package managedrun

import (
	"testing"
)

// CanTransition is the whole lifecycle in one table, and every operator and
// audit reads it as the definition of what a run may do next. The existing cases
// walk Transition, which checks preconditions as well — useful, but it means a
// missing edge can hide behind a precondition that refused first. This case
// enumerates every (from, to) pair, so the table is pinned as a table: exactly
// the declared edges are allowed and every other pair is refused.

var allStages = []Stage{Queued, Planning, Confirming, Executing, Reviewing, Completed, Failed, Closed}

func TestCanTransitionDeclaresExactlyTheAllowedEdges(t *testing.T) {
	allowed := map[[2]Stage]bool{
		{Queued, Planning}:      true,
		{Planning, Confirming}:  true,
		{Confirming, Executing}: true,
		{Confirming, Closed}:    true,
		{Executing, Reviewing}:  true,
		{Executing, Failed}:     true,
		{Reviewing, Completed}:  true,
		{Reviewing, Failed}:     true,
		// Anything unfinished may be closed by a human. The rule is written as
		// "not terminal", so it covers Queued, Planning, Confirminq and Executing
		// as well as the two named cases above.
		{Queued, Closed}:    true,
		{Planning, Closed}:  true,
		{Executing, Closed}: true,
		{Reviewing, Closed}: true,
	}
	for _, from := range allStages {
		for _, to := range allStages {
			want := allowed[[2]Stage{from, to}]
			got := CanTransition(from, to)
			if got != want {
				t.Fatalf("%s -> %s: got %v, want %v", from, to, got, want)
			}
		}
	}
	// Self-transitions are never edges: a stage that could "move to itself" would
	// make progress counters and audit trails count a non-event.
	for _, stage := range allStages {
		if CanTransition(stage, stage) {
			t.Fatalf("%s can transition to itself", stage)
		}
	}
	// No terminal stage may leave. This is the rule that keeps a completed run
	// from being re-opened by a late result, and it is the one that would be
	// easiest to lose while adding an edge for something else.
	for _, stage := range allStages {
		if !stage.Terminal() {
			continue
		}
		for _, to := range allStages {
			if CanTransition(stage, to) && to != Closed {
				t.Fatalf("terminal %s reached %s", stage, to)
			}
			if to == Closed && CanTransition(stage, to) {
				t.Fatalf("terminal %s was closed again", stage)
			}
		}
	}
}

func TestTerminalStagesAreExactlyTheThreeEndStates(t *testing.T) {
	// Terminal is the predicate the closure rule is built on, so it has to name
	// exactly the three end states — one too many would let a live stage be
	// closed without going through the table, one too few would let a finished
	// run accept a late result.
	for _, stage := range allStages {
		want := stage == Completed || stage == Failed || stage == Closed
		if stage.Terminal() != want {
			t.Fatalf("%s: Terminal()=%v, want %v", stage, stage.Terminal(), want)
		}
	}
}

func TestNoUnfinishedStageIsTerminalBeforeItsOwnOutcome(t *testing.T) {
	// Every stage before an outcome must be reachable from Queued by following
	// declared edges only. If an edge were dropped, the stage would still exist
	// in the enum but no run could ever arrive at it — a stage that is
	// unreachable is a stage whose rules no case can exercise.
	reachable := map[Stage]bool{Queued: true}
	for changed := true; changed; {
		changed = false
		for _, from := range allStages {
			if !reachable[from] {
				continue
			}
			for _, to := range allStages {
				if CanTransition(from, to) && !reachable[to] {
					reachable[to] = true
					changed = true
				}
			}
		}
	}
	for _, stage := range allStages {
		if !reachable[stage] {
			t.Fatalf("%s is unreachable from Queued", stage)
		}
	}
}
