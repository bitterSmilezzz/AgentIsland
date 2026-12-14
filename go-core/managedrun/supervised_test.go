package managedrun

import (
	"errors"
	"testing"
	"time"
)

func readyLifecycle(t *testing.T) Lifecycle {
	t.Helper()
	lifecycle := New()
	for _, stage := range []Stage{Planning, Confirming} {
		if err := lifecycle.Transition(stage); err != nil {
			t.Fatalf("fixture: cannot reach %s: %v", stage, err)
		}
	}
	lifecycle.PlanReady = true
	lifecycle.PlanConfirmed = true
	return lifecycle
}

func startFixture(t *testing.T) (*ProjectAuthorization, RunTarget, Lifecycle) {
	t.Helper()
	project, target := launchFixture(t)
	return project, target, readyLifecycle(t)
}

func startRun(t *testing.T, launcher *fakeLauncher) SupervisedRun {
	t.Helper()
	project, target, lifecycle := startFixture(t)
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal != nil {
		t.Fatalf("fixture: a ready run must start: %v", refusal)
	}
	return run
}

func superviseCode(t *testing.T, err error) SuperviseCode {
	t.Helper()
	var refusal *SuperviseError
	// A nil *SuperviseError stored in an error interface is not nil, so it has
	// to be rejected here rather than dereferenced.
	if err == nil || !errors.As(err, &refusal) || refusal == nil {
		t.Fatalf("want a *SuperviseError, got %T: %v", err, err)
	}
	return refusal.Code
}

// Invariant 1: no plan confirmation, no process. The stage machine's answer
// has to be a precondition for spawning, not a suggestion checked afterwards.
func TestStartSupervisedRunRefusesBeforeSpawningWithoutPlanConfirmation(t *testing.T) {
	project, target, lifecycle := startFixture(t)
	lifecycle.PlanConfirmed = false
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal == nil || refusal.Kind != StartRefusedByLifecycle {
		t.Fatalf("an unconfirmed plan must be refused by the stage machine, got %v", refusal)
	}
	if launcher.starts != 0 {
		t.Fatalf("no process may be started before the plan is confirmed, Start ran %d time(s)", launcher.starts)
	}
	if !refusal.RefusedBeforeSpawn() {
		t.Fatal("a lifecycle refusal happens before any process exists")
	}
}

// The same for a run that is not at the confirming stage at all.
func TestStartSupervisedRunRefusesOutsideTheConfirmingStage(t *testing.T) {
	project, target, _ := startFixture(t)
	lifecycle := New()
	lifecycle.PlanReady = true
	lifecycle.PlanConfirmed = true
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal == nil || refusal.Kind != StartRefusedByLifecycle {
		t.Fatalf("a queued run must not start, got %v", refusal)
	}
	if launcher.starts != 0 {
		t.Fatal("a queued run must not start a process")
	}
}

// A launch refusal propagates as a launch refusal, keeping the authorization
// versus handshake distinction the caller needs.
func TestStartSupervisedRunPropagatesTheLaunchRefusal(t *testing.T) {
	project, target, lifecycle := startFixture(t)
	if err := project.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal == nil || refusal.Kind != StartRefusedByLaunch {
		t.Fatalf("an unauthorized project must be a launch refusal, got %v", refusal)
	}
	if refusal.Launch == nil || refusal.Launch.Kind != LaunchNotAuthorized {
		t.Fatalf("the launch refusal must travel with it: %+v", refusal.Launch)
	}
	if launcher.starts != 0 {
		t.Fatal("an unauthorized project must not start a process")
	}
}

// The happy path: all three parts come back together, and the lease names the
// pid the session verified.
func TestStartSupervisedRunTiesProcessStageAndLeaseTogether(t *testing.T) {
	launcher := &fakeLauncher{pid: 42}
	run := startRun(t, launcher)
	if run.Lifecycle.Stage != Executing {
		t.Fatalf("the stage must advance with the process, got %s", run.Lifecycle.Stage)
	}
	if run.PID() != 42 {
		t.Fatalf("the run owns the verified pid, got %d", run.PID())
	}
	if run.Lease == nil {
		t.Fatal("a started run must have a lease, or nobody can ever reclaim it")
	}
	if run.Lease.Stage != string(Executing) || run.Lease.PID == nil || *run.Lease.PID != 42 {
		t.Fatalf("the lease must describe the run that just started: %+v", run.Lease)
	}
	if launcher.stops != 0 {
		t.Fatal("a successful start must leave the process running")
	}
	if run.IsInconsistent() {
		t.Fatal("a started run has a process and an executing stage, so it is consistent")
	}
}

// The stage machine can agree to the preconditions and still refuse the step
// to executing -- planner and executor being the same role does exactly that.
// The process is already running by then, so it has to be reclaimed.
func TestStartSupervisedRunReclaimsTheProcessWhenTheStageRefusesToAdvance(t *testing.T) {
	project, target, lifecycle := startFixture(t)
	lifecycle.Planner = "runner-a"
	lifecycle.Executor = "runner-a"
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal == nil || refusal.Kind != StartRefusedByTransition {
		t.Fatalf("a stage that refuses executing must be reported as a transition refusal, got %v", refusal)
	}
	if refusal.Detail != string(SameRole) {
		t.Fatalf("the refusal must keep the stage machine's own code, got %q", refusal.Detail)
	}
	if launcher.starts != 1 || launcher.stops != 1 {
		t.Fatalf("the started process must be reclaimed: starts=%d stops=%d", launcher.starts, launcher.stops)
	}
	if refusal.RefusedBeforeSpawn() {
		t.Fatal("a transition refusal happens after the process exists")
	}
}

// A policy the lease layer refuses is a configuration error. The process is
// already running, so it has to be stopped -- a process with no lease is a
// process nobody will ever reclaim.
func TestStartSupervisedRunReclaimsTheProcessWhenTheLeasePolicyIsInvalid(t *testing.T) {
	project, target, lifecycle := startFixture(t)
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 1000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal == nil || refusal.Kind != StartRefusedByLease {
		t.Fatalf("an unusable lease policy must be a lease refusal, got %v", refusal)
	}
	if launcher.starts != 1 || launcher.stops != 1 {
		t.Fatalf("the started process must be reclaimed: starts=%d stops=%d", launcher.starts, launcher.stops)
	}
	if refusal.RefusedBeforeSpawn() {
		t.Fatal("a lease refusal happens after the process exists")
	}
}

// Invariant 2, the ordinary shape: the process is still running, so nothing
// moves and the session stays.
func TestObserveExitLeavesARunningRunAlone(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, waitDone: false}
	run := startRun(t, launcher)
	exit, done, err := run.ObserveExit()
	if err != nil {
		t.Fatalf("a running process is not an error: %v", err)
	}
	if done || exit != "" {
		t.Fatalf("a running process has not exited: done=%v exit=%q", done, exit)
	}
	if run.Lifecycle.Stage != Executing || run.Session.Launcher == nil {
		t.Fatal("a running process must leave the session and the executing stage in place")
	}
}

// A clean exit means the work is done: the run goes to review, the process is
// forgotten and the lease stops naming a pid.
func TestObserveExitMovesACleanExitToReviewing(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(0)}
	run := startRun(t, launcher)
	exit, done, err := run.ObserveExit()
	if err != nil || !done || exit != RunExitCompleted {
		t.Fatalf("a zero exit must be completed: exit=%q done=%v err=%v", exit, done, err)
	}
	if run.Lifecycle.Stage != Reviewing {
		t.Fatalf("a clean exit must move the run to reviewing, got %s", run.Lifecycle.Stage)
	}
	if run.Session.Launcher != nil || run.PID() != 0 {
		t.Fatal("the session must be forgotten once the process is gone")
	}
	if run.Lease.Stage != string(Reviewing) || run.Lease.PID != nil {
		t.Fatalf("the lease must stop naming a pid: %+v", run.Lease)
	}
	if run.IsInconsistent() {
		t.Fatal("a reviewed run has no process, so it is consistent")
	}
}

// A non-zero exit is a failure and must say so with the status.
func TestObserveExitFailsANonZeroExit(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(3)})
	exit, done, err := run.ObserveExit()
	if err != nil || !done || exit != RunExitFailed {
		t.Fatalf("a non-zero exit must be a failure: exit=%q done=%v err=%v", exit, done, err)
	}
	if run.Lifecycle.Stage != Failed {
		t.Fatalf("the run must end failed, got %s", run.Lifecycle.Stage)
	}
	if run.Lifecycle.Termination.Error != "runner exited with status 3" {
		t.Fatalf("the exit status must be recorded, got %q", run.Lifecycle.Termination.Error)
	}
}

// A process killed by a signal has no exit code and did not finish its work.
func TestObserveExitFailsASignalDeath(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42, waitDone: true, waitCode: nil})
	exit, done, err := run.ObserveExit()
	if err != nil || !done || exit != RunExitFailed {
		t.Fatalf("a signal death must be a failure: exit=%q done=%v err=%v", exit, done, err)
	}
	if run.Lifecycle.Stage != Failed || run.Lifecycle.Termination.Error != "runner terminated by a signal" {
		t.Fatalf("a signal death must be recorded as such, got %s / %q", run.Lifecycle.Stage, run.Lifecycle.Termination.Error)
	}
}

// A run whose failure was already reported keeps the runner's own words: the
// exit status is a later, poorer account of the same event.
func TestObserveExitKeepsTheReportedFailureReason(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(1), lines: []string{"RESULT 1 failed disk full"}}
	run := startRun(t, launcher)
	if _, err := run.ReadAndAcceptReport(time.Second); err != nil {
		t.Fatalf("fixture: the failure report must be accepted: %v", err)
	}
	if run.Lifecycle.Termination.Error != "disk full" {
		t.Fatalf("fixture: the report must record its detail, got %q", run.Lifecycle.Termination.Error)
	}
	if _, done, err := run.ObserveExit(); err != nil || !done {
		t.Fatalf("fixture: the exit must be observed: done=%v err=%v", done, err)
	}
	if run.Lifecycle.Termination.Error != "disk full" {
		t.Fatalf("an exit status must not overwrite the reported reason, got %q", run.Lifecycle.Termination.Error)
	}
	if run.Session.Launcher != nil || run.Lease.PID != nil {
		t.Fatal("the process must still be forgotten and the lease cleared")
	}
}

// There is nothing left to observe once the process is gone.
func TestObserveExitRefusesARunThatAlreadyExited(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(0)})
	if _, _, err := run.ObserveExit(); err != nil {
		t.Fatalf("fixture: the first observation must succeed: %v", err)
	}
	if _, _, err := run.ObserveExit(); superviseCode(t, err) != SuperviseNoProcess {
		t.Fatalf("a second observation has no process, got %v", err)
	}
}

// A broken pipe is a transport failure, not a refused line.
func TestObserveExitReportsATransportFailure(t *testing.T) {
	cause := errors.New("wait failed")
	run := startRun(t, &fakeLauncher{pid: 42, waitErr: cause})
	_, _, err := run.ObserveExit()
	if superviseCode(t, err) != SuperviseTransport {
		t.Fatalf("a failing wait is a transport failure, got %v", err)
	}
	if !errors.Is(err, cause) {
		t.Fatal("the transport error must stay reachable")
	}
}

// The heartbeat is the supervisor's whole job: it must record the stage the run
// is at now, or recovery reads an old stage.
func TestHeartbeatKeepsTheLeaseDescribingNow(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42})
	if !run.Heartbeat(2000) {
		t.Fatal("a heartbeat that moves the clock forward must report progress")
	}
	if run.Lease.RenewedAtMs != 2000 || run.Lease.Renewals != 1 {
		t.Fatalf("the lease must move to the heartbeat instant: %+v", run.Lease)
	}
	if run.Lease.Stage != string(Executing) || run.Lease.PID == nil || *run.Lease.PID != 42 {
		t.Fatalf("the lease must describe the executing run: %+v", run.Lease)
	}
	if _, done, err := run.ObserveExit(); err != nil || done {
		t.Fatalf("fixture: the run must still be running: done=%v err=%v", done, err)
	}
}

// A clock that went backwards does not advance the instant, but the beat still
// counts: stopping would declare a live run dead.
func TestHeartbeatCountsABeatThatDidNotMoveTheClock(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42})
	if run.Heartbeat(500) {
		t.Fatal("a heartbeat before the lease instant must not move it")
	}
	if run.Lease.Renewals != 1 || run.Lease.RenewedAtMs != 1000 {
		t.Fatalf("the beat must count and the instant must stay: %+v", run.Lease)
	}
}

// After an exit the lease has to follow the stage and drop the pid.
func TestHeartbeatSyncsTheLeaseAfterAnExit(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(0)})
	if _, done, err := run.ObserveExit(); err != nil || !done {
		t.Fatalf("fixture: the exit must be observed: done=%v err=%v", done, err)
	}
	if !run.Heartbeat(3000) {
		t.Fatal("the heartbeat must still advance the instant")
	}
	if run.Lease.Stage != string(Reviewing) || run.Lease.PID != nil {
		t.Fatalf("the lease must follow the stage and drop the pid: %+v", run.Lease)
	}
}

// Invariant 3: cancel reaches both halves, and the lease says so.
func TestCancelByUserStopsTheProcessAndUpdatesTheLease(t *testing.T) {
	launcher := &fakeLauncher{pid: 42}
	run := startRun(t, launcher)
	if err := run.CancelByUser(); err != nil {
		t.Fatalf("cancelling a running run must succeed: %v", err)
	}
	if run.Lifecycle.Stage != Closed || run.Lifecycle.Termination.Code != TerminationCancelled.Code {
		t.Fatalf("the run must end cancelled, got %s / %q", run.Lifecycle.Stage, run.Lifecycle.Termination.Code)
	}
	if launcher.stops != 1 {
		t.Fatalf("the process must be stopped exactly once, stops=%d", launcher.stops)
	}
	if run.Session.Launcher != nil || run.Lease.Stage != string(Closed) || run.Lease.PID != nil {
		t.Fatalf("the session and the lease must reflect the cancel: %+v", run.Lease)
	}
	if run.IsInconsistent() {
		t.Fatal("a cancelled run has no process, so it is consistent")
	}
}

// A cancel on a run whose process already exited still ends the run, and says
// there was nothing left to stop rather than pretending it stopped something.
func TestCancelByUserReportsAProcessThatIsAlreadyGone(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(0)}
	run := startRun(t, launcher)
	if _, done, err := run.ObserveExit(); err != nil || !done {
		t.Fatalf("fixture: the exit must be observed: done=%v err=%v", done, err)
	}
	if err := run.CancelByUser(); superviseCode(t, err) != SuperviseNoProcess {
		t.Fatalf("the caller must be told the process is gone, got %v", err)
	}
	if launcher.stops != 0 {
		t.Fatalf("nothing was running, so nothing may be stopped: stops=%d", launcher.stops)
	}
	if run.Lifecycle.Stage != Closed || run.Lease.Stage != string(Closed) || run.Lease.PID != nil {
		t.Fatalf("the run must still be recorded as cancelled: %+v / %+v", run.Lifecycle, run.Lease)
	}
}

// The inconsistency judgement is the layer's own alarm: either half updated
// alone has to be visible.
func TestIsInconsistentFlagsAProcessAndAStageThatDisagree(t *testing.T) {
	confirming := readyLifecycle(t)
	if (SupervisedRun{Lifecycle: confirming}).IsInconsistent() {
		t.Fatal("a confirming run without a process is a consistent shape")
	}
	if !(SupervisedRun{Lifecycle: confirming, Session: RunSession{Launcher: &fakeLauncher{pid: 42}}}).IsInconsistent() {
		t.Fatal("a process outside executing is inconsistent")
	}
	executing := readyLifecycle(t)
	if err := executing.Transition(Executing); err != nil {
		t.Fatal(err)
	}
	if !(SupervisedRun{Lifecycle: executing}).IsInconsistent() {
		t.Fatal("an executing run without a process is inconsistent")
	}
	if (SupervisedRun{Lifecycle: executing, Session: RunSession{Launcher: &fakeLauncher{pid: 42}}}).IsInconsistent() {
		t.Fatal("an executing run with a process is a consistent shape")
	}
}

// A report is applied to the stage and the lease together.
func TestReadAndAcceptReportMovesTheStageAndTheLease(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, lines: []string{"RESULT 1 ok"}}
	run := startRun(t, launcher)
	outcome, err := run.ReadAndAcceptReport(time.Second)
	if err != nil {
		t.Fatalf("a valid report must be accepted: %v", err)
	}
	if outcome.Kind != ReportSucceeded || outcome.Stage != Reviewing {
		t.Fatalf("the report must move the run to reviewing: %+v", outcome)
	}
	if run.Lease.Stage != string(Reviewing) {
		t.Fatalf("the lease must follow the report: %+v", run.Lease)
	}
}

// Anything that is not the protocol is refused whole, and the stage stays put.
func TestReadAndAcceptReportRefusesAMalformedLineWhole(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, lines: []string{"hello there"}}
	run := startRun(t, launcher)
	_, err := run.ReadAndAcceptReport(time.Second)
	if superviseCode(t, err) != SuperviseRefused {
		t.Fatalf("a malformed line must be refused, got %v", err)
	}
	var refusal *SuperviseError
	if !errors.As(err, &refusal) || refusal.Report != ReportMalformed {
		t.Fatalf("the refusal must say it was malformed, got %v", err)
	}
	if run.Lifecycle.Stage != Executing {
		t.Fatalf("a refused line must not move the stage, got %s", run.Lifecycle.Stage)
	}
}

// A stale claim is refused before the stage is even looked at: a machine that
// has been replaced has nothing to say.
func TestReadAndAcceptReportRefusesAStaleClaimBeforeTheStage(t *testing.T) {
	launcher := &fakeLauncher{pid: 42, lines: []string{"HB 1"}}
	run := startRun(t, launcher)
	run.Lifecycle.ClaimVersion = 2
	run.Lifecycle.Stage = Closed
	_, err := run.ReadAndAcceptReport(time.Second)
	var refusal *SuperviseError
	if !errors.As(err, &refusal) || refusal.Report != ReportStaleClaim {
		t.Fatalf("a stale claim must win over the terminal stage, got %v", err)
	}
}

// A broken pipe is reported as transport, with its cause intact.
func TestReadAndAcceptReportReportsATransportFailure(t *testing.T) {
	cause := errors.New("pipe closed")
	launcher := &fakeLauncher{pid: 42}
	run := startRun(t, launcher)
	launcher.lineErr = cause
	_, err := run.ReadAndAcceptReport(time.Second)
	if superviseCode(t, err) != SuperviseTransport {
		t.Fatalf("a failing read is a transport failure, got %v", err)
	}
	if !errors.Is(err, cause) {
		t.Fatal("the transport error must stay reachable")
	}
}

// There is nothing to read once the process is gone.
func TestReadAndAcceptReportRefusesARunWithNoProcess(t *testing.T) {
	run := startRun(t, &fakeLauncher{pid: 42, waitDone: true, waitCode: intPtr(0)})
	if _, done, err := run.ObserveExit(); err != nil || !done {
		t.Fatalf("fixture: the exit must be observed: done=%v err=%v", done, err)
	}
	if _, err := run.ReadAndAcceptReport(time.Second); superviseCode(t, err) != SuperviseNoProcess {
		t.Fatalf("a run with no process must refuse the read, got %v", err)
	}
}
