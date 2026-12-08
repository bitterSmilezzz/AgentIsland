package managedrun

import "testing"

func intPtr(v int) *int { return &v }

func TestExitZeroAdvancesToReview(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	exit, termination := ApplyExit(&life, intPtr(0))
	if exit != RunExitCompleted || life.Stage != Reviewing {
		t.Fatalf("exit %s stage %s", exit, life.Stage)
	}
	if termination.Code != TerminationCompleted.Code {
		t.Fatalf("termination: %+v", termination)
	}
}

func TestANonZeroExitFailsWithTheStatusCode(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	exit, termination := ApplyExit(&life, intPtr(3))
	if exit != RunExitFailed || life.Stage != Failed {
		t.Fatalf("exit %s stage %s", exit, life.Stage)
	}
	if termination.Error != "runner exited with status 3" {
		t.Fatalf("termination: %+v", termination)
	}
}

func TestASignalDeathIsAFailureNotAPendingRun(t *testing.T) {
	/* A run killed by a signal never reports a result. Leaving the stage at
	 * executing would make the scheduler wait for something that cannot come. */
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	exit, termination := ApplyExit(&life, nil)
	if exit != RunExitFailed || life.Stage != Failed {
		t.Fatalf("exit %s stage %s", exit, life.Stage)
	}
	if termination.Error != "runner terminated by a signal" {
		t.Fatalf("termination: %+v", termination)
	}
}

func TestAHeartbeatLeavesTheStageAlone(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 2}
	outcome, refusal := ApplyReport(&life, "HB 2")
	if refusal != "" || outcome.Kind != ReportHeartbeat || life.Stage != Executing {
		t.Fatalf("outcome %+v refusal %q stage %s", outcome, refusal, life.Stage)
	}
}

func TestAStaleClaimIsRefusedBeforeAnythingElse(t *testing.T) {
	/* The replaced machine still holds its pipe. Its words are not evaluated at
	 * all — not even to say the stage was wrong. */
	life := Lifecycle{Stage: Executing, ClaimVersion: 5}
	for _, line := range []string{"HB 4", "RESULT 4 ok", "RESULT 4 failed x"} {
		if _, refusal := ApplyReport(&life, line); refusal != ReportStaleClaim {
			t.Fatalf("%q: got %q, want a stale-claim refusal", line, refusal)
		}
		if life.Stage != Executing {
			t.Fatalf("%q changed the stage to %s", line, life.Stage)
		}
	}
}

func TestALateReportCannotReachAFinishedRun(t *testing.T) {
	life := Lifecycle{Stage: Closed, ClaimVersion: 1}
	if _, refusal := ApplyReport(&life, "RESULT 1 ok"); refusal != ReportLate {
		t.Fatalf("got %q, want a late refusal", refusal)
	}
	if life.Stage != Closed {
		t.Fatalf("a finished run was rewritten: %s", life.Stage)
	}
}

func TestAReportFromTheWrongStageIsRefused(t *testing.T) {
	life := Lifecycle{Stage: Confirming, ClaimVersion: 1, PlanReady: true}
	for _, line := range []string{"RESULT 1 ok", "RESULT 1 failed early"} {
		if _, refusal := ApplyReport(&life, line); refusal != ReportWrongStage {
			t.Fatalf("%q: got %q, want a wrong-stage refusal", line, refusal)
		}
	}
}

func TestASuccessAdvancesToReviewAndAFailureEnds(t *testing.T) {
	success := Lifecycle{Stage: Executing, ClaimVersion: 1}
	outcome, refusal := ApplyReport(&success, "RESULT 1 ok")
	if refusal != "" || outcome.Stage != Reviewing || success.Stage != Reviewing {
		t.Fatalf("success: %+v %q stage %s", outcome, refusal, success.Stage)
	}
	failure := Lifecycle{Stage: Executing, ClaimVersion: 1}
	outcome, refusal = ApplyReport(&failure, "RESULT 1 failed disk full")
	if refusal != "" || outcome.Stage != Failed || failure.Stage != Failed {
		t.Fatalf("failure: %+v %q stage %s", outcome, refusal, failure.Stage)
	}
	if failure.Termination.Error != "disk full" {
		t.Fatalf("termination: %+v", failure.Termination)
	}
}

func TestAFailureWithoutAReasonStillRecordsOne(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	if _, refusal := ApplyReport(&life, "RESULT 1 failed"); refusal != "" {
		t.Fatalf("refusal %q", refusal)
	}
	if life.Stage != Failed || life.Termination.Error != "runner reported failure" {
		t.Fatalf("stage %s termination %+v", life.Stage, life.Termination)
	}
}

func TestAMalformedLineIsRefusedBeforeStateIsTouched(t *testing.T) {
	life := Lifecycle{Stage: Executing, ClaimVersion: 1}
	if _, refusal := ApplyReport(&life, "RESULT 1 ok extra"); refusal != ReportMalformed {
		t.Fatalf("got %q, want a malformed refusal", refusal)
	}
	if life.Stage != Executing {
		t.Fatalf("a malformed line changed the stage: %s", life.Stage)
	}
}

// The two refusals can both apply at once: a replaced machine reporting after
// the run already ended. The order decides the answer, and the archive checks
// the claim first — a machine that was replaced has nothing to say, not even
// that the run is over.
func TestAStaleClaimWinsOverALateReport(t *testing.T) {
	life := Lifecycle{Stage: Closed, ClaimVersion: 5}
	if _, refusal := ApplyReport(&life, "RESULT 4 ok"); refusal != ReportStaleClaim {
		t.Fatalf("got %q, want stale_claim to be decided first", refusal)
	}
	/* With the current claim the same line is late instead. */
	if _, refusal := ApplyReport(&life, "RESULT 5 ok"); refusal != ReportLate {
		t.Fatalf("got %q, want a late refusal for the current claim", refusal)
	}
}
