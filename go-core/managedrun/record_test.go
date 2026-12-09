package managedrun

import "testing"

// TASK-03 的重启恢复计划：租约扫描说「这条租约过期了」，记录回答「它现在什么阶段」。
// 判据的核心不是分类本身，而是三条纪律：只算不写、读不出就不决定、四类分开。

func recordOf(runID, stage string) RecordLookup {
	return RecordLookup{Record: &RunRecord{RunID: runID, Stage: stage, ClaimVersion: 1}}
}

func TestPlanRecoveryReclaimsOnlyARecordThatStillSaysExecuting(t *testing.T) {
	sweep := LeaseSweep{Orphaned: []string{"run-a", "run-b"}}
	report := PlanRecovery(sweep, func(runID string) RecordLookup {
		if runID == "run-a" {
			return recordOf(runID, "executing")
		}
		return recordOf(runID, "reviewing")
	})
	if len(report.Reclaimed) != 1 || report.Reclaimed[0].RunID != "run-a" || report.Reclaimed[0].Reason != OrphanAfterRestart {
		t.Fatalf("only the still-executing record is reclaimed: %+v", report.Reclaimed)
	}
	if len(report.Untouched) != 1 || report.Untouched[0] != "run-b" {
		t.Fatalf("a record that left executing is left alone: %+v", report.Untouched)
	}
}

// The reason the plan does not reuse Reconcile: the record carries no pid and no
// renewal time, so asking it "is the lease fresh" would answer with reasons that
// belong to the other layer.
func TestPlanRecoveryTrustsTheRecordOverALeftoverLease(t *testing.T) {
	for _, stage := range []string{"completed", "failed", "closed", "queued", "planning", "confirming", "reviewing"} {
		report := PlanRecovery(LeaseSweep{Orphaned: []string{"run"}}, func(string) RecordLookup {
			return recordOf("run", stage)
		})
		if len(report.Reclaimed) != 0 || len(report.Untouched) != 1 {
			t.Fatalf("%s: expected untouched, got %+v", stage, report)
		}
	}
}

// Missing information never changes somebody else's state: all three unreadable
// shapes land in unknown with their own code, so a report can tell them apart.
func TestPlanRecoveryNeverDecidesOnUnreadableRecords(t *testing.T) {
	for _, test := range []struct {
		name   string
		lookup RecordLookup
		code   string
	}{{
		name: "missing", lookup: RecordLookup{Missing: true}, code: "record_missing",
	}, {
		name: "unreadable", lookup: RecordLookup{UnreadableReason: "record_too_large"}, code: "record_too_large",
	}, {
		name: "identity mismatch", lookup: RecordLookup{Record: &RunRecord{RunID: "other", Stage: "executing"}}, code: "record_identity_mismatch",
	}, {
		name: "unknown stage", lookup: recordOf("run", "halfway"), code: "record_unknown_stage",
	}} {
		report := PlanRecovery(LeaseSweep{Orphaned: []string{"run"}}, func(string) RecordLookup { return test.lookup })
		if len(report.Reclaimed) != 0 {
			t.Fatalf("%s: nothing may be reclaimed, got %+v", test.name, report.Reclaimed)
		}
		if len(report.Unknown) != 1 || report.Unknown[0].Reason != test.code || report.Unknown[0].RunID != "run" {
			t.Fatalf("%s: got %+v", test.name, report.Unknown)
		}
	}
	// No lookup at all is the same shape: nobody can read records, so nobody
	// decides.
	if report := PlanRecovery(LeaseSweep{Orphaned: []string{"run"}}, nil); len(report.Reclaimed) != 0 || len(report.Unknown) != 1 {
		t.Fatalf("a nil lookup: %+v", report)
	}
}

// The sweep's own three classes pass through unchanged: the plan adds the
// record's opinion, it does not re-litigate the lease.
func TestPlanRecoveryCarriesTheSweepClassesThrough(t *testing.T) {
	sweep := LeaseSweep{
		Alive:     []string{"run-alive"},
		Untouched: []string{"run-idle"},
		Unknown:   []UnknownRun{{RunID: "run-bad", Reason: "lease_unreadable"}},
	}
	report := PlanRecovery(sweep, func(string) RecordLookup {
		t.Fatal("no record may be read when nothing is orphaned")
		return RecordLookup{}
	})
	if len(report.Alive) != 1 || report.Alive[0] != "run-alive" {
		t.Fatalf("alive: %+v", report.Alive)
	}
	if len(report.Untouched) != 1 || report.Untouched[0] != "run-idle" {
		t.Fatalf("untouched: %+v", report.Untouched)
	}
	if len(report.Unknown) != 1 || report.Unknown[0].Reason != "lease_unreadable" {
		t.Fatalf("unknown: %+v", report.Unknown)
	}
	if len(report.Reclaimed) != 0 {
		t.Fatalf("nothing is reclaimed here: %+v", report.Reclaimed)
	}
}
