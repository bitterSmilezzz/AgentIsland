package managedrun

import "fmt"

// Two judgements sit between a real process and the stage machine. Both are pure
// so they can be pinned without spawning anything: how an exit status is
// classified, and how a runner's report line moves the run.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_supervise.rs.
// The spawning, the pipe and the stop sequence are not ported: they need an
// executor decision this build has not made.

// RunExit is what a finished process means for the run.
type RunExit string

const (
	RunExitCompleted RunExit = "completed"
	RunExitFailed    RunExit = "failed"
)

// ClassifyExit reads an exit code (nil means the process died from a signal).
// A process that dies from a signal did not finish its work, so it is a failure
// with its own wording — the scheduler must not wait for a result that will
// never arrive.
func ClassifyExit(code *int) (RunExit, Termination) {
	if code != nil && *code == 0 {
		return RunExitCompleted, TerminationCompleted
	}
	if code != nil {
		return RunExitFailed, Termination{Code: TerminationFailed.Code, Error: fmt.Sprintf("runner exited with status %d", *code)}
	}
	return RunExitFailed, Termination{Code: TerminationFailed.Code, Error: "runner terminated by a signal"}
}

// ApplyExit moves the run after a classified exit: success advances to review,
// failure ends the run. A refused transition is not an error here — the stage
// machine already refused it, and applying what it refused would be the bug.
func ApplyExit(lifecycle *Lifecycle, code *int) (RunExit, Termination) {
	exit, termination := ClassifyExit(code)
	/* The transition writes its own generic reason, so the classified one is
	 * applied after it — otherwise the runner's detail is lost. */
	if exit == RunExitCompleted {
		_ = lifecycle.Transition(Reviewing)
	} else {
		_ = lifecycle.Transition(Failed)
	}
	lifecycle.Termination = termination
	return exit, termination
}

// ReportOutcome is one accepted report line, applied to the stage machine.
type ReportOutcome struct {
	Kind  ReportKind
	Stage Stage
}

// ApplyReport applies one parsed report to the run, with the four refusals the
// archive names. The order matters: a stale claim is refused before anything
// else, because a machine that has been replaced has nothing to say — not even
// whether the stage is right.
func ApplyReport(lifecycle *Lifecycle, line string) (ReportOutcome, ReportRefusal) {
	report, ok := ParseReport(line)
	if !ok {
		return ReportOutcome{}, ReportMalformed
	}
	if report.ClaimVersion < lifecycle.ClaimVersion {
		return ReportOutcome{}, ReportStaleClaim
	}
	if lifecycle.Stage.Terminal() {
		return ReportOutcome{}, ReportLate
	}
	switch report.Kind {
	case ReportHeartbeat:
		return ReportOutcome{Kind: ReportHeartbeat, Stage: lifecycle.Stage}, ""
	case ReportSucceeded, ReportFailed:
		if lifecycle.Stage != Executing {
			return ReportOutcome{}, ReportWrongStage
		}
		if report.Kind == ReportSucceeded {
			if err := lifecycle.Transition(Reviewing); err != nil {
				return ReportOutcome{}, ReportWrongStage
			}
			return ReportOutcome{Kind: ReportSucceeded, Stage: Reviewing}, ""
		}
		explanation := TrimSpaceOr(report.Detail, "runner reported failure")
		if err := lifecycle.Transition(Failed); err != nil {
			return ReportOutcome{}, ReportWrongStage
		}
		/* Same order as ApplyExit: the runner's own words replace the generic one. */
		lifecycle.Termination = Termination{Code: TerminationFailed.Code, Error: explanation}
		return ReportOutcome{Kind: ReportFailed, Stage: Failed}, ""
	}
	return ReportOutcome{}, ReportMalformed
}

// TrimSpaceOr returns value when it carries text and the fallback otherwise, so
// a failure whose reason cannot be stated still records why it failed.
func TrimSpaceOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
