package managedrun

import "strings"

// After a crash or a quit, the disk still says some run is executing. On the
// next start it is almost certainly gone; left alone it would sit in
// "executing" forever.
//
// The judgement is the LEASE, not the pid. A pid is reused: when the old run's
// number is taken by another process, kill(pid, 0) succeeds and a dead run looks
// alive — worse than not checking at all, because the cleanup is then skipped.
// The pid is still recorded, but only to say why a run was reclaimed.

// RunSnapshot is the little that is read from disk and matters to the verdict.
type RunSnapshot struct {
	RunID          string
	Stage          string
	LeaseRenewedMs int64
	PID            *uint32
}

// Reconciliation is what should happen to one snapshot.
type Reconciliation string

const (
	LeaveAlone      Reconciliation = "leave_alone"
	NotExecuting    Reconciliation = "not_executing"
	KeepRunning     Reconciliation = "keep_running"
	ReclaimOrphaned Reconciliation = "reclaim_orphaned"
	UnknownStage    Reconciliation = "unknown_stage"
)

// The two reasons an orphan is reclaimed, kept distinct so a report can say
// which one it was.
const (
	OrphanLeaseExpired = "run lease expired after restart"
	OrphanNoPID        = "run recorded no runner pid"
)

// Reconcile decides what to do with a snapshot. The clock and the TTL are
// supplied by the caller, so "expired" never depends on how fast a test runs.
func Reconcile(snapshot RunSnapshot, nowMs, leaseTTLMs int64) Reconciliation {
	stage := strings.TrimSpace(snapshot.Stage)
	executing := false
	switch stage {
	case string(Completed), string(Failed), string(Closed):
		return LeaveAlone
	case string(Executing):
		executing = true
	case string(Queued), string(Planning), string(Confirming), string(Reviewing):
		executing = false
	default:
		return UnknownStage
	}
	if !executing {
		return NotExecuting
	}
	age := nowMs - snapshot.LeaseRenewedMs
	if age <= leaseTTLMs {
		return KeepRunning
	}
	return ReclaimOrphaned
}

// OrphanReason names why a reclaimed run was judged an orphan. It never
// overrides the verdict: a reused pid is exactly the trap that makes a pid
// useless as evidence.
func OrphanReason(snapshot RunSnapshot) string {
	if snapshot.PID == nil {
		return OrphanNoPID
	}
	return OrphanLeaseExpired
}

// ApplyReclaim is the only place a verdict changes state: an orphaned executing
// run becomes failed with its reason. The stage machine refuses the transition
// itself if the run is already terminal, so that rule is not repeated here —
// two copies of one rule drift apart.
func ApplyReclaim(lifecycle *Lifecycle, snapshot RunSnapshot, nowMs, leaseTTLMs int64) Reconciliation {
	verdict := Reconcile(snapshot, nowMs, leaseTTLMs)
	if verdict == ReclaimOrphaned && lifecycle.Stage == Executing {
		if err := lifecycle.Transition(Failed); err == nil {
			lifecycle.Termination = Termination{Code: TerminationFailed.Code, Error: OrphanReason(snapshot)}
		}
	}
	return verdict
}
