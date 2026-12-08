// Package managedrun holds the state machine a managed run walks.
//
// It is a pure judgement layer: no IO, no process, no clock. The requirement
// (TASK-03) names eight stages — 排队/规划/确认/执行/审查/完成/失败/关闭 — plus the
// cross-round rules: a plan comes first, a finished run is never revived by a
// late result, and a rerun starts a new run instead of rewriting the old one.
//
// Ported from the archived implementation
// (archive/rust-final-2026-11-29:app/src-tauri/src/run_lifecycle.rs) with two
// deliberate divergences recorded in docs/spec/待决项对照.md 第四节: the archived
// Resume lets a confirming run skip plan_confirmed, and its AcceptResult can
// reach Completed from any non-terminal stage. Those two are decisions, not
// details, so this port keeps them out and leaves the behaviour narrower.
package managedrun

// Stage is one step of a managed run.
type Stage string

const (
	Queued     Stage = "queued"
	Planning   Stage = "planning"
	Confirming Stage = "confirming"
	Executing  Stage = "executing"
	Reviewing  Stage = "reviewing"
	Completed  Stage = "completed"
	Failed     Stage = "failed"
	Closed     Stage = "closed"
)

// Terminal reports whether a run at this stage has ended. A terminal run can
// only be reopened by a rerun, which produces a new run.
func (s Stage) Terminal() bool {
	return s == Completed || s == Failed || s == Closed
}

// Refusal is the fixed code for a rejected transition. It never carries
// context: the caller knows which transition it attempted.
type Refusal string

const (
	IllegalTransition Refusal = "illegal_transition"
	PlanNotReady      Refusal = "plan_not_ready"
	NotConfirmed      Refusal = "not_confirmed"
	SameRole          Refusal = "same_role"
	RunAlreadyEnded   Refusal = "run_already_ended"
	NotResumable      Refusal = "not_resumable"
	StaleClaim        Refusal = "stale_execution_claim"
)

// Error lets a refusal travel as an error while staying a fixed code: callers
// compare the code, never the message.
func (r Refusal) Error() string { return string(r) }

// CanTransition is the declared table. Every cell is a statement, not a chain
// of ifs: an operator reading this function learns the whole lifecycle.
func CanTransition(from, to Stage) bool {
	switch {
	case from == Queued && to == Planning:
		return true
	case from == Planning && to == Confirming:
		return true
	case from == Confirming && to == Executing:
		return true
	case from == Confirming && to == Closed:
		return true
	case from == Executing && to == Reviewing:
		return true
	case from == Executing && to == Failed:
		return true
	case from == Reviewing && to == Completed:
		return true
	case from == Reviewing && to == Failed:
		return true
	case !from.Terminal() && to == Closed:
		return true
	}
	return false
}

// Lifecycle is the judgement state of one run.
type Lifecycle struct {
	Stage         Stage
	PlanReady     bool
	PlanConfirmed bool
	Planner       string
	Executor      string
	Termination   Termination
	ClaimVersion  uint64
}

// Termination records why a run ended, so 完成/失败/关闭 stay distinguishable.
type Termination struct {
	Code  string
	Error string
}

var (
	TerminationCompleted = Termination{Code: "completed"}
	TerminationFailed    = Termination{Code: "failed"}
	TerminationCancelled = Termination{Code: "cancelled_by_user"}
	TerminationClosed    = Termination{Code: "closed_by_operator"}
	TerminationReclaimed = Termination{Code: "reclaimed_after_disconnect"}
)

// New starts a run at Queued with the first claim version.
func New() Lifecycle { return Lifecycle{Stage: Queued, ClaimVersion: 1} }

// Transition applies one declared step, refusing it when the table has no such
// edge or when the target stage has a precondition that is not met.
func (l *Lifecycle) Transition(to Stage) error {
	if !CanTransition(l.Stage, to) {
		return IllegalTransition
	}
	switch to {
	case Executing:
		if !l.PlanReady {
			return PlanNotReady
		}
		if !l.PlanConfirmed {
			return NotConfirmed
		}
		if l.Planner != "" && l.Executor != "" && l.Planner == l.Executor {
			return SameRole
		}
	case Confirming:
		l.PlanReady = true
		l.PlanConfirmed = false
	}
	l.Stage = to
	/* Every terminal stage carries a reason: 完成/失败/关闭 must stay
	 * distinguishable to the audit, however the run got there. */
	switch to {
	case Completed:
		l.Termination = TerminationCompleted
	case Failed:
		l.Termination = Termination{Code: TerminationFailed.Code, Error: "execution_failed"}
	case Closed:
		if l.Termination.Code == "" {
			l.Termination = TerminationClosed
		}
	}
	return nil
}

// AcceptResult takes a completion or failure from a non-terminal run. A late
// result never rewrites a finished one: otherwise a closed run would be
// reported as completed and the ledger and audit would disagree.
func (l *Lifecycle) AcceptResult(outcome Stage) error {
	if l.Stage.Terminal() {
		return RunAlreadyEnded
	}
	if outcome != Completed && outcome != Failed {
		return IllegalTransition
	}
	/* Narrower than the archived port on purpose: a result is accepted only from
	 * Reviewing, so a run cannot skip the review gate. See the package comment. */
	if l.Stage != Reviewing {
		return IllegalTransition
	}
	l.Stage = outcome
	if outcome == Completed {
		l.Termination = TerminationCompleted
	} else {
		l.Termination = Termination{Code: TerminationFailed.Code, Error: "execution_failed"}
	}
	return nil
}

// CancelByUser ends an unfinished run as cancelled rather than plain closed.
func (l *Lifecycle) CancelByUser() error {
	if l.Stage.Terminal() {
		return RunAlreadyEnded
	}
	l.Stage = Closed
	l.Termination = TerminationCancelled
	return nil
}

// CloseByOperator ends an unfinished run as closed, keeping the operator note.
func (l *Lifecycle) CloseByOperator() error {
	if l.Stage.Terminal() {
		return RunAlreadyEnded
	}
	l.Stage = Closed
	l.Termination = TerminationClosed
	return nil
}

// Resume continues a run that is still unfinished. Narrower than the archived
// port: a confirming run must still confirm its plan before executing.
func (l *Lifecycle) Resume() error {
	switch l.Stage {
	case Executing:
		return nil
	case Confirming:
		if !l.PlanConfirmed {
			return NotConfirmed
		}
		l.Stage = Executing
		return nil
	case Completed, Failed, Closed:
		return NotResumable
	}
	return IllegalTransition
}

// Rerun starts a new run from Queued and leaves the previous one untouched:
// history is not rewritten, so the planner carries over but the executor does
// not.
func (l Lifecycle) Rerun() Lifecycle {
	next := New()
	next.Planner = l.Planner
	return next
}

// ReclaimAfterDisconnect hands the run to a new executor and bumps the claim
// version, so a result from the previous executor is refused as stale.
func (l *Lifecycle) ReclaimAfterDisconnect(executor string) (uint64, error) {
	if l.Stage.Terminal() {
		return 0, RunAlreadyEnded
	}
	l.ClaimVersion++
	l.Executor = executor
	return l.ClaimVersion, nil
}

// AcceptClaimedResult checks the claim before accepting, so two executors on
// one run cannot both report an outcome.
func (l *Lifecycle) AcceptClaimedResult(executor string, claimVersion uint64, outcome Stage) error {
	if l.Executor != executor || l.ClaimVersion != claimVersion {
		return StaleClaim
	}
	return l.AcceptResult(outcome)
}
