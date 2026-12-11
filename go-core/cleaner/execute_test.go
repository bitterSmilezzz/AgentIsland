package cleaner

import (
	"testing"

	"agentisland.local/core/trees"
)

// SUP-01: execution and verification. The two halves are separate facts, and the
// cases here pin that they stay separate: what was signalled, and what actually
// exited afterwards.

func TestExecuteSignalsOnlyTheStepsThatPermitIt(t *testing.T) {
	plan := KillPlan{Steps: []KillStep{
		{PID: 120, Action: PlanSignal},
		{PID: 121, Action: PlanPidReused},
		{PID: 122, Action: PlanSignal},
		{PID: 123, Action: PlanGone},
	}}
	var touched []int
	signalled := Execute(plan, func(pid int) { touched = append(touched, pid) })
	if len(touched) != 2 || touched[0] != 120 || touched[1] != 122 {
		t.Fatalf("touched = %v, want exactly the signal steps in order", touched)
	}
	if len(signalled) != 2 || signalled[0] != 120 || signalled[1] != 122 {
		t.Fatalf("signalled = %v, want [120 122]", signalled)
	}
}

func TestExecuteOnAnAllRefusalPlanTouchesNothing(t *testing.T) {
	// The most important case: a plan where every step refused must not reach a
	// single process. A loop that forgot the action check would pass the case
	// above only if it also happened to skip by another route.
	plan := KillPlan{Steps: []KillStep{
		{PID: 130, Action: PlanNoIdentity},
		{PID: 131, Action: PlanProtectedPid},
		{PID: 132, Action: PlanOrphanNoEvidence},
	}}
	called := false
	if signalled := Execute(plan, func(int) { called = true }); called || len(signalled) != 0 {
		t.Fatalf("an all-refusal plan signalled %v (touched=%v)", signalled, called)
	}
}

func TestVerifySeparatesConfirmedExitFromStillRunning(t *testing.T) {
	// 200 exited, 201 is still there, 202 is a zombie (already gone).
	table := []trees.Hit{
		planHit(201, 42, "agent"),
		{PID: 202, PPID: 42, Name: "agent", Path: "/usr/local/bin/agent", Zombie: true},
	}
	signalled := []KillStep{{PID: 200}, {PID: 201}, {PID: 202}}
	memory := map[int]uint64{200: 1024, 201: 4096, 202: 8192}
	got := Verify(table, signalled, memory)
	if len(got.Confirmed) != 2 || got.Confirmed[0] != 200 || got.Confirmed[1] != 202 {
		t.Fatalf("confirmed = %v, want [200 202]", got.Confirmed)
	}
	if len(got.StillRunning) != 1 || got.StillRunning[0] != 201 {
		t.Fatalf("still running = %v, want [201]", got.StillRunning)
	}
	// Only the confirmed ones count. Adding the survivor's 4096 would be a number
	// that is too large by construction.
	if got.ReclaimedMemoryBytes != 1024+8192 {
		t.Fatalf("reclaimed = %d, want %d", got.ReclaimedMemoryBytes, 1024+8192)
	}
}

func TestVerifySkipsPidsBelowTheTargetFloor(t *testing.T) {
	// Even if a bad plan named one, the receipt must not describe it as a process
	// this run confirmed: nothing was allowed to signal it in the first place.
	got := Verify(nil, []KillStep{{PID: 1}, {PID: 0}}, map[int]uint64{1: 100})
	if len(got.Confirmed) != 0 || len(got.StillRunning) != 0 || got.ReclaimedMemoryBytes != 0 {
		t.Fatalf("verification of protected pids = %+v, want an empty result", got)
	}
}

func TestSignalledStepsMatchesThePlanRefusals(t *testing.T) {
	plan := KillPlan{Steps: []KillStep{
		{PID: 120, Action: PlanSignal},
		{PID: 121, Action: PlanParentChanged},
		{PID: 122, Action: PlanOrphanNeedsNaming},
	}}
	steps := plan.SignalledSteps()
	if len(steps) != 1 || steps[0].PID != 120 {
		t.Fatalf("signalled steps = %+v, want only 120", steps)
	}
	if plan.Signals() != len(steps) {
		t.Fatalf("Signals() = %d but SignalledSteps() = %d", plan.Signals(), len(steps))
	}
}

func TestSelfAndAncestorsIsNeverEmptyAndStaysBounded(t *testing.T) {
	// An empty whitelist does not mean "nobody is protected", it means the
	// protection was switched off. That is the failure this case exists to catch.
	protected := SelfAndAncestors()
	if len(protected) == 0 {
		t.Fatal("the whitelist is empty, which switches the protection off")
	}
	if len(protected) > 64 {
		t.Fatalf("whitelist has %d entries, more than the 64-hop bound", len(protected))
	}
	for pid := range protected {
		if pid <= 1 {
			t.Fatalf("whitelist contains pid %d, which means the walk went past the root", pid)
		}
	}
}
