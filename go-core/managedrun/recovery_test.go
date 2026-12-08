package managedrun

import "testing"

func snapshotAt(stage string, renewedMs int64, pid *uint32) RunSnapshot {
	return RunSnapshot{RunID: "run-1", Stage: stage, LeaseRenewedMs: renewedMs, PID: pid}
}

func TestATerminalRunIsLeftAlone(t *testing.T) {
	for _, stage := range []string{"completed", "failed", "closed"} {
		if got := Reconcile(snapshotAt(stage, 0, nil), 10_000_000, 60_000); got != LeaveAlone {
			t.Fatalf("%s: got %s, want leave_alone", stage, got)
		}
	}
}

func TestANonExecutingRunIsNotReclaimed(t *testing.T) {
	for _, stage := range []string{"queued", "planning", "confirming", "reviewing"} {
		if got := Reconcile(snapshotAt(stage, 0, nil), 10_000_000, 60_000); got != NotExecuting {
			t.Fatalf("%s: got %s, want not_executing", stage, got)
		}
	}
}

func TestAFreshLeaseKeepsTheRunEvenWithoutAPID(t *testing.T) {
	/* A crash can happen before the pid is written. The lease is the evidence,
	 * so a fresh one keeps the run: reclaiming on a missing pid would kill a run
	 * that may still be working. */
	if got := Reconcile(snapshotAt("executing", 9_950_000, nil), 10_000_000, 60_000); got != KeepRunning {
		t.Fatalf("fresh lease without pid: got %s, want keep_running", got)
	}
}

func TestAnExpiredLeaseReclaimsWithoutAskingTheProcess(t *testing.T) {
	/* The pid belongs to a process that answers kill(pid, 0) — a reused number. A
	 * verdict based on that would keep a dead run alive forever, so the lease
	 * decides and the pid only explains. */
	live := uint32(4242)
	verdict := Reconcile(snapshotAt("executing", 1_000, &live), 10_000_000, 60_000)
	if verdict != ReclaimOrphaned {
		t.Fatalf("expired lease with a live pid: got %s, want reclaim_orphaned", verdict)
	}
	if reason := OrphanReason(snapshotAt("executing", 1_000, &live)); reason != OrphanLeaseExpired {
		t.Fatalf("reason: got %q, want the lease-expired wording", reason)
	}
	if reason := OrphanReason(snapshotAt("executing", 1_000, nil)); reason != OrphanNoPID {
		t.Fatalf("reason without pid: got %q, want the no-pid wording", reason)
	}
}

func TestTheLeaseBoundaryIsInclusive(t *testing.T) {
	if got := Reconcile(snapshotAt("executing", 9_940_000, nil), 10_000_000, 60_000); got != KeepRunning {
		t.Fatalf("exactly one TTL of age: got %s, want keep_running", got)
	}
	if got := Reconcile(snapshotAt("executing", 9_939_999, nil), 10_000_000, 60_000); got != ReclaimOrphaned {
		t.Fatalf("one millisecond past the TTL: got %s, want reclaim_orphaned", got)
	}
}

func TestAnUnrecognisedStageIsNotGuessed(t *testing.T) {
	if got := Reconcile(snapshotAt("half-way", 0, nil), 10_000_000, 60_000); got != UnknownStage {
		t.Fatalf("unknown stage: got %s, want unknown_stage", got)
	}
}

func TestReclaimMarksTheExecutingRunFailedWithItsReason(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	stale := snapshotAt("executing", 1_000, nil)
	if got := ApplyReclaim(&life, stale, 10_000_000, 60_000); got != ReclaimOrphaned {
		t.Fatalf("verdict: %s", got)
	}
	if life.Stage != Failed {
		t.Fatalf("stage: %s, want failed", life.Stage)
	}
	if life.Termination.Error != OrphanNoPID {
		t.Fatalf("termination: %+v, want the reason in the error", life.Termination)
	}
}

func TestReclaimNeverTouchesAnAlreadyFinishedRun(t *testing.T) {
	/* The verdict already says leave_alone for a terminal run; this pins that
	 * ApplyReclaim does not re-implement the rule and force a change. */
	life := Lifecycle{Stage: Completed, ClaimVersion: 1}
	if got := ApplyReclaim(&life, snapshotAt("completed", 0, nil), 10_000_000, 60_000); got != LeaveAlone {
		t.Fatalf("verdict: %s", got)
	}
	if life.Stage != Completed {
		t.Fatalf("a finished run was rewritten: %s", life.Stage)
	}
}
