package managedrun

import "time"

// StartRefusalKind is which layer refused to start a supervised run.
type StartRefusalKind string

const (
	StartRefusedByLifecycle StartRefusalKind = "lifecycle"
	// StartRefusedByTransition is a stage machine that agreed to the
	// preconditions and then refused the step to executing. The process had
	// already started at that point and was reclaimed, so it is deliberately
	// not the same class as a pre-spawn lifecycle refusal.
	StartRefusedByTransition StartRefusalKind = "transition"
	StartRefusedByLaunch     StartRefusalKind = "launch"
	StartRefusedByLease      StartRefusalKind = "lease"
)

// StartRefusal is why a supervised run did not start.
type StartRefusal struct {
	Kind   StartRefusalKind
	Detail string
	// Launch carries the launch-layer refusal when that is the cause, so a
	// caller can tell an authorization problem from a handshake one.
	Launch *LaunchRefusal
}

func (r StartRefusal) Error() string {
	if r.Detail == "" {
		return string(r.Kind)
	}
	return string(r.Kind) + ": " + r.Detail
}

// RefusedBeforeSpawn reports whether this refusal happened before any process
// existed. The lifecycle precondition is checked first and is therefore the
// only class that guarantees it; a launch refusal defers to its own answer,
// and a transition or lease refusal happens after the process was started.
func (r StartRefusal) RefusedBeforeSpawn() bool {
	switch r.Kind {
	case StartRefusedByLifecycle:
		return true
	case StartRefusedByLaunch:
		return r.Launch != nil && r.Launch.RefusedBeforeSpawn()
	}
	return false
}

// SuperviseCode is which class a supervision step failed in.
type SuperviseCode string

const (
	// SuperviseNoProcess means the run has no process left to observe.
	SuperviseNoProcess SuperviseCode = "runner_already_exited"
	// SuperviseTransport means the pipe to the runner failed.
	SuperviseTransport SuperviseCode = "runner_transport_failed"
	// SuperviseRefused means a line arrived and the run refused it.
	SuperviseRefused SuperviseCode = "runner_report_refused"
)

// SuperviseError is why an observation or a report could not be applied. The
// classes stay apart because the caller's next step differs: a broken pipe
// means the run is over, a refused line means the runner said something it
// should not have, and no process means there is nothing left to read.
type SuperviseError struct {
	Code   SuperviseCode
	Report ReportRefusal
	Cause  error
}

func (e *SuperviseError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == SuperviseRefused && e.Report != "" {
		return string(e.Report)
	}
	if e.Cause != nil {
		return string(e.Code) + ": " + e.Cause.Error()
	}
	return string(e.Code)
}

// Unwrap keeps the transport error reachable for errors.Is/As.
func (e *SuperviseError) Unwrap() error { return e.Cause }

// SupervisedRun is one run that has a process, a stage machine and a lease
// tied together. The three cannot be updated independently: a stage that says
// "executing" with a dead process is the state this layer exists to prevent.
type SupervisedRun struct {
	Lifecycle     Lifecycle
	Session       RunSession
	Lease         *RunLease
	leasePersist  LeasePersister
	runID         string
	lastNowMs     int64
	recordPersist RecordPersister
}

// PID is the process this run owns.
func (s SupervisedRun) PID() uint32 { return s.Session.PID() }

// Heartbeat renews the lease at nowMs. The snapshot (stage and pid) is kept in
// step by the step that changes it -- opening, an observed exit, an accepted
// report, a cancel -- so a heartbeat only has to move the instant. Recovery
// reads that snapshot; renewing an out-of-date stage would keep a dead run
// declared alive.
func (s *SupervisedRun) Heartbeat(nowMs int64) bool {
	if s.Lease == nil {
		return false
	}
	s.lastNowMs = nowMs
	ok := s.Lease.Renew(nowMs)
	_ = s.flushDisk()
	return ok
}

// ObserveExit checks whether the process has finished and, when it has, moves
// the run to the matching stage. This is invariant 2 of the archived layer: a
// process that died must not leave the stage at "executing", because the
// scheduler would then wait for a result that will never arrive.
//
// It reports exited=false while the process still runs. Once it has finished,
// the session is cleared and the lease stops naming a pid. A run that already
// ended keeps the reason it recorded: an exit status arriving later is a
// poorer account of the same event and must not overwrite the runner's own
// words.
func (s *SupervisedRun) ObserveExit() (RunExit, bool, *SuperviseError) {
	if s.Session.Launcher == nil {
		return "", false, &SuperviseError{Code: SuperviseNoProcess}
	}
	code, done, err := s.Session.Launcher.TryWait()
	if err != nil {
		return "", false, &SuperviseError{Code: SuperviseTransport, Cause: err}
	}
	if !done {
		return "", false, nil
	}
	exit, _ := ClassifyExit(code)
	if !s.Lifecycle.Stage.Terminal() {
		ApplyExit(&s.Lifecycle, code)
	}
	s.Session = RunSession{}
	s.syncLease()
	return exit, true, nil
}

// ReadAndAcceptReport reads one line from the runner and applies it. The
// refusals come from ApplyReport; a pipe failure is a transport refusal.
func (s *SupervisedRun) ReadAndAcceptReport(timeout time.Duration) (ReportOutcome, *SuperviseError) {
	if s.Session.Launcher == nil {
		return ReportOutcome{}, &SuperviseError{Code: SuperviseNoProcess}
	}
	line, err := s.Session.Launcher.ReadLine(timeout)
	if err != nil {
		return ReportOutcome{}, &SuperviseError{Code: SuperviseTransport, Cause: err}
	}
	outcome, refusal := ApplyReport(&s.Lifecycle, line)
	if refusal != "" {
		return ReportOutcome{}, &SuperviseError{Code: SuperviseRefused, Report: refusal}
	}
	s.syncLease()
	return outcome, nil
}

// IsInconsistent reports a process and a stage that disagree: a process still
// running outside "executing", or "executing" with no process. Either shape
// means the two views were updated separately.
func (s SupervisedRun) IsInconsistent() bool {
	return (s.Session.Launcher != nil) != (s.Lifecycle.Stage == Executing)
}

// CancelByUser ends the run and stops the process. The order is deliberate:
// the stage and the lease record the run as ended first, then the process is
// asked to stop. The other order can leave a dead process with the stage still
// at "executing", which is exactly what invariant 2 forbids. If the process is
// already gone the run is still cancelled, and the caller is told there was
// nothing left to stop.
func (s *SupervisedRun) CancelByUser() error {
	if err := s.Lifecycle.CancelByUser(); err != nil {
		return err
	}
	s.syncLeaseCleared()
	if s.Session.Launcher == nil {
		return &SuperviseError{Code: SuperviseNoProcess}
	}
	err := s.Session.Abort()
	s.Session = RunSession{}
	return err
}

// syncLease records the current stage and pid without renewing: the instant
// only moves on a heartbeat, but the snapshot must describe the run as it is.
func (s *SupervisedRun) syncLease() {
	if s.Lease == nil {
		return
	}
	s.Lease.Update(string(s.Lifecycle.Stage), runPIDPtr(s.PID()))
	_ = s.flushDisk()
}

// syncLeaseCleared records the stage with no process, for when the process is
// gone or about to be stopped.
func (s *SupervisedRun) syncLeaseCleared() {
	if s.Lease == nil {
		return
	}
	s.Lease.Update(string(s.Lifecycle.Stage), nil)
	_ = s.flushDisk()
}

// BindLeasePersister attaches disk mirroring for recovery. It must be set
// before the first flush on a path that should survive process exit.
func (s *SupervisedRun) BindLeasePersister(p LeasePersister) { s.leasePersist = p }

// BindRecordPersister mirrors stage changes to run records.
func (s *SupervisedRun) BindRecordPersister(runID string, p RecordPersister) {
	s.runID = runID
	s.recordPersist = p
}

func (s *SupervisedRun) flushLease() error {
	if s.leasePersist == nil || s.Lease == nil {
		return nil
	}
	if s.Lifecycle.Stage.Terminal() {
		return s.leasePersist.Clear(s.Lease.RunID)
	}
	return s.leasePersist.Persist(s.Lease)
}

// StartSupervisedRun ties a real process to the stage machine in the only
// order that keeps the three invariants:
//
//  1. **No plan confirmation, no process.** The stage machine's precondition
//     is checked before anything is spawned; not after. The lifecycle answer
//     alone is "whoever calls decides" -- here it becomes a precondition for
//     starting a process at all.
//  2. **A process that dies must not leave the stage at "executing".**
//     Appearing to run while not running is worse than a clear failure: the
//     scheduler waits for a result that will never come.
//  3. **Cancel has to reach both the stage and the process.**
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_supervise.rs,
// which defines this order rather than leaving it open. The command itself
// comes from the launcher, so what the process does is still the caller's
// decision.
//
// Every failure after the process exists reclaims it. That is not tidiness: a
// started process with no lease has nobody to reclaim it, and a started
// process whose stage did not advance violates invariant 2 immediately.
func StartSupervisedRun(
	lifecycle Lifecycle,
	project *ProjectAuthorization,
	target RunTarget,
	role RunRole,
	claimVersion uint64,
	runnerID string,
	generation uint64,
	echoTimeout time.Duration,
	launcher RunnerLauncher,
	policy LeasePolicy,
	nowMs int64,
	persist LeasePersister,
	recordPersist RecordPersister,
) (SupervisedRun, *StartRefusal) {
	// Invariant 1: the stage machine decides before anything is started.
	if lifecycle.Stage != Confirming || !lifecycle.PlanReady || !lifecycle.PlanConfirmed {
		return SupervisedRun{}, &StartRefusal{Kind: StartRefusedByLifecycle, Detail: "run is not ready to execute"}
	}

	session, refusal := LaunchRun(project, target, role, claimVersion, runnerID, generation, echoTimeout, launcher)
	if refusal != nil {
		return SupervisedRun{}, &StartRefusal{Kind: StartRefusedByLaunch, Detail: refusal.Error(), Launch: refusal}
	}

	// Invariant 2: the stage must advance with the process. If it refuses,
	// the process has to go -- "stage did not change but the process is
	// running" is exactly the violation this layer prevents.
	if err := lifecycle.Transition(Executing); err != nil {
		_ = session.Abort()
		return SupervisedRun{}, &StartRefusal{Kind: StartRefusedByTransition, Detail: err.Error()}
	}

	// A lease that cannot be opened is a misconfigured policy, and a run with
	// a process but no lease is a run nobody will ever reclaim.
	lease, err := OpenLease(target.RunID, string(lifecycle.Stage), runPIDPtr(session.PID()), nowMs, policy)
	if err != nil {
		_ = session.Abort()
		return SupervisedRun{}, &StartRefusal{Kind: StartRefusedByLease, Detail: err.Error()}
	}

	run := SupervisedRun{
		Lifecycle: lifecycle, Session: session, Lease: lease,
		leasePersist: persist, runID: target.RunID, lastNowMs: nowMs,
		recordPersist: recordPersist,
	}
	if persist != nil || recordPersist != nil {
		if err := run.flushDisk(); err != nil {
			_ = session.Abort()
			return SupervisedRun{}, &StartRefusal{Kind: StartRefusedByLease, Detail: err.Error()}
		}
	}
	return run, nil
}

func runPIDPtr(pid uint32) *uint32 {
	if pid == 0 {
		return nil
	}
	return &pid
}
