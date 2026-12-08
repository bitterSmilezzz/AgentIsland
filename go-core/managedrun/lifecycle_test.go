package managedrun

import (
	"errors"
	"testing"
)

func planned(t *testing.T, executor string) Lifecycle {
	t.Helper()
	life := New()
	life.Planner = "planner-a"
	life.Executor = executor
	if err := life.Transition(Planning); err != nil {
		t.Fatal(err)
	}
	if err := life.Transition(Confirming); err != nil {
		t.Fatal(err)
	}
	return life
}

func TestHappyPathWalksTheDeclaredStages(t *testing.T) {
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	for _, stage := range []Stage{Executing, Reviewing, Completed} {
		if err := life.Transition(stage); err != nil {
			t.Fatalf("step to %s: %v", stage, err)
		}
	}
	if life.Stage != Completed || !life.Stage.Terminal() {
		t.Fatalf("final stage: %s", life.Stage)
	}
	if life.Termination.Code != TerminationCompleted.Code {
		t.Fatalf("termination: %+v", life.Termination)
	}
}

func TestPlanFirstBlocksExecutionUntilReadyAndConfirmed(t *testing.T) {
	life := planned(t, "worker-b")
	if err := life.Transition(Executing); !errors.Is(err, NotConfirmed) {
		t.Fatalf("unconfirmed plan: got %v, want not_confirmed", err)
	}
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatalf("confirmed plan: %v", err)
	}
	bare := New()
	if err := bare.Transition(Executing); !errors.Is(err, IllegalTransition) {
		t.Fatalf("queued to executing: got %v, want illegal_transition", err)
	}
}

func TestPlannerMayNotAlsoExecute(t *testing.T) {
	life := planned(t, "planner-a")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); !errors.Is(err, SameRole) {
		t.Fatalf("same planner and executor: got %v, want same_role", err)
	}
}

func TestRefusedTransitionLeavesStageUntouched(t *testing.T) {
	life := New()
	if err := life.Transition(Executing); !errors.Is(err, IllegalTransition) {
		t.Fatalf("queued to executing: %v", err)
	}
	if life.Stage != Queued {
		t.Fatalf("a refused transition changed the stage: %s", life.Stage)
	}
}

func TestLateResultNeverRevivesAFinishedRun(t *testing.T) {
	for _, end := range []Stage{Completed, Failed, Closed} {
		life := planned(t, "worker-b")
		life.PlanConfirmed = true
		if err := life.Transition(Executing); err != nil {
			t.Fatal(err)
		}
		if err := life.Transition(Reviewing); err != nil {
			t.Fatal(err)
		}
		if end == Closed {
			if err := life.CloseByOperator(); err != nil {
				t.Fatal(err)
			}
		} else if err := life.Transition(end); err != nil {
			t.Fatal(err)
		}
		before := life.Stage
		if err := life.AcceptResult(Completed); !errors.Is(err, RunAlreadyEnded) {
			t.Fatalf("after %s: got %v, want run_already_ended", end, err)
		}
		if life.Stage != before {
			t.Fatalf("a late result rewrote %s into %s", before, life.Stage)
		}
	}
}

// The port is narrower than the archive in two places. Both are decisions, so
// the tests below pin the narrower behaviour rather than the archived one.
func TestResultCannotSkipTheReviewGate(t *testing.T) {
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	if err := life.AcceptResult(Completed); !errors.Is(err, IllegalTransition) {
		t.Fatalf("result straight from executing: got %v, want illegal_transition", err)
	}
}

func TestResumeOfAConfirmingRunStillNeedsThePlanConfirmed(t *testing.T) {
	life := planned(t, "worker-b")
	if err := life.Resume(); !errors.Is(err, NotConfirmed) {
		t.Fatalf("resume without confirmation: got %v, want not_confirmed", err)
	}
	life.PlanConfirmed = true
	if err := life.Resume(); err != nil {
		t.Fatalf("resume with confirmation: %v", err)
	}
	if life.Stage != Executing {
		t.Fatalf("resumed stage: %s", life.Stage)
	}
}

func TestRerunStartsANewRunAndKeepsHistory(t *testing.T) {
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	if err := life.Transition(Reviewing); err != nil {
		t.Fatal(err)
	}
	if err := life.Transition(Failed); err != nil {
		t.Fatal(err)
	}
	next := life.Rerun()
	if next.Stage != Queued || next.ClaimVersion != 1 {
		t.Fatalf("rerun starts at queued with claim 1: %+v", next)
	}
	if life.Stage != Failed {
		t.Fatalf("the previous run was rewritten: %s", life.Stage)
	}
	if next.Planner != life.Planner || next.Executor != "" {
		t.Fatalf("planner carries over, executor does not: %+v", next)
	}
}

func TestClaimVersionGuardsAgainstTwoExecutors(t *testing.T) {
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	version, err := life.ReclaimAfterDisconnect("worker-c")
	if err != nil {
		t.Fatal(err)
	}
	if err := life.Transition(Reviewing); err != nil {
		t.Fatal(err)
	}
	if err := life.AcceptClaimedResult("worker-b", version-1, Completed); !errors.Is(err, StaleClaim) {
		t.Fatalf("the previous executor: got %v, want stale_execution_claim", err)
	}
	if err := life.AcceptClaimedResult("worker-c", version, Completed); err != nil {
		t.Fatalf("the current executor: %v", err)
	}
}

func TestHumanCanCloseAnyUnfinishedRun(t *testing.T) {
	for _, stage := range []Stage{Planning, Confirming, Executing, Reviewing} {
		life := planned(t, "worker-b")
		life.PlanConfirmed = true
		switch stage {
		case Executing:
			if err := life.Transition(Executing); err != nil {
				t.Fatal(err)
			}
		case Reviewing:
			if err := life.Transition(Executing); err != nil {
				t.Fatal(err)
			}
			if err := life.Transition(Reviewing); err != nil {
				t.Fatal(err)
			}
		case Planning:
			life = Lifecycle{Stage: Planning, ClaimVersion: 1}
		}
		if err := life.CloseByOperator(); err != nil {
			t.Fatalf("close from %s: %v", stage, err)
		}
		if life.Stage != Closed || life.Termination.Code != TerminationClosed.Code {
			t.Fatalf("close from %s: %s %+v", stage, life.Stage, life.Termination)
		}
	}
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	if err := life.CancelByUser(); err != nil {
		t.Fatal(err)
	}
	if life.Termination.Code != TerminationCancelled.Code {
		t.Fatalf("cancel is distinguishable from close: %+v", life.Termination)
	}
}

func TestResumeOnlyAppliesToUnfinishedRuns(t *testing.T) {
	life := planned(t, "worker-b")
	life.PlanConfirmed = true
	if err := life.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	if err := life.Resume(); err != nil {
		t.Fatalf("an executing run can resume: %v", err)
	}
	if err := life.Transition(Reviewing); err != nil {
		t.Fatal(err)
	}
	if err := life.Transition(Completed); err != nil {
		t.Fatal(err)
	}
	if err := life.Resume(); !errors.Is(err, NotResumable) {
		t.Fatalf("a finished run: got %v, want not_resumable", err)
	}
}
