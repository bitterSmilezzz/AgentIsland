package cleaner

import (
	"fmt"

	"agentisland.local/core/trees"
)

// SUP-01: the kill plan. Ported from archive/rust-final-2026-11-29:app/src-tauri/src/cleaner.rs
// (PlanAction / KillStep / KillPlan / identity / plan).
//
// Plan decides, for every process a scan named, whether a signal may be sent. It
// is a pure function: it reads two process tables the caller captured (the scan
// table and a fresh re-check) and a set of profile ids with recent session
// activity. It performs no IO and sends no signal, which is what makes the whole
// safety rule testable without a process table.
//
// The ordering of refusals is the safety property, not a style choice: a pid
// below the target floor is refused before its identity is even considered, and
// an unrecorded identity is refused before anything is sent. "Could not compare"
// therefore never means "proceed".

// PlanAction is the decision for one pid. Only PlanSignal permits a signal.
type PlanAction string

const (
	PlanSignal PlanAction = "signal"
	// PlanPidReused: the fresh table has a different executable at this pid.
	PlanPidReused PlanAction = "pid_reused"
	// PlanNoIdentity: no executable identity was recorded, so nothing can be checked.
	PlanNoIdentity PlanAction = "no_identity"
	// PlanGone: the process is already absent, or is a zombie.
	PlanGone PlanAction = "gone"
	// PlanProtectedPid: pid at or below MinTargetPID (kill(2) would take a process group).
	PlanProtectedPid PlanAction = "protected_pid"
	// PlanOwnProcess: this build or one of its ancestors.
	PlanOwnProcess PlanAction = "own_process"
	// PlanOrphanNoEvidence: an orphan whose profile still shows session activity after all.
	PlanOrphanNoEvidence PlanAction = "orphan_no_evidence"
	// PlanOrphanNeedsNaming: an orphan inside a batch run, which must be named one by one.
	PlanOrphanNeedsNaming PlanAction = "orphan_needs_naming"
)

// Signals reports whether this action permits a signal. Exactly one action does.
func (a PlanAction) Signals() bool { return a == PlanSignal }

// Label is the one phrase an operator reads next to the pid.
func (a PlanAction) Label() string {
	switch a {
	case PlanSignal:
		return "终止"
	case PlanPidReused:
		return "跳过：PID 已被复用"
	case PlanNoIdentity:
		return "跳过：没记到可执行身份，无法复核"
	case PlanGone:
		return "跳过：进程已不在"
	case PlanProtectedPid:
		return "跳过：受保护的 PID"
	case PlanOwnProcess:
		return "跳过：这是本进程或它的上级"
	case PlanOrphanNoEvidence:
		return "跳过：孤儿身份缺少活动佐证"
	case PlanOrphanNeedsNaming:
		return "跳过：孤儿必须逐条点名"
	}
	return string(a)
}

// Identity is the list identity of one anomaly. It carries ProfileID because the
// same pid can match two profiles at once (a GUI app and its CLI helper can share
// a name); a "type-pid" pair would collide and the operator would see one row for
// two different reports.
func (a Anomaly) Identity() string {
	return fmt.Sprintf("%s-%s-%d", a.ProfileID, a.Type.Label(), a.PID)
}

// KillStep is one pid in the plan, in kill order.
type KillStep struct {
	PID int
	// Identity is what this build believed it was about to touch. It travels with
	// the step so the receipt can name the target even when the action is a refusal.
	Identity string
	Action   PlanAction
	// Anomaly names the report this step was derived from: a descendant has no
	// report of its own, so this is how it is traced back to one.
	Anomaly string
}

// KillPlan is the ordered list of steps. An empty plan is a valid answer.
type KillPlan struct {
	Steps []KillStep
}

// Signals reports how many steps would actually send a signal.
func (p KillPlan) Signals() int {
	count := 0
	for _, step := range p.Steps {
		if step.Action.Signals() {
			count++
		}
	}
	return count
}

// SignalTargets names the pids, in kill order, that would actually be signalled.
// The order is part of the answer: it is the order KillOrder produced.
func (p KillPlan) SignalTargets() []int {
	var out []int
	for _, step := range p.Steps {
		if step.Action.Signals() {
			out = append(out, step.PID)
		}
	}
	return out
}

// PlanInput is the whole of what the rule is allowed to see.
type PlanInput struct {
	Anomalies []Anomaly
	// Scanned is the table the anomalies were derived from.
	Scanned []trees.Hit
	// Fresh is a re-read taken immediately before planning. The two tables are the
	// window in which a pid can be reused, which is exactly what the identity
	// comparison is watching.
	Fresh []trees.Hit
	// Own is this build own pid and its ancestors: never targets.
	Own map[int]bool
	// RecentlyActive is the set of profile ids whose session files were written
	// inside the orphan evidence window. The caller computes it; this package
	// performs no IO, so the set is an input like any other.
	RecentlyActive map[string]bool
	// Batch is a run with no named targets. An orphan never enters one.
	Batch bool
}

// LooksOrphan is the archive two-part rule: a launchd parent AND no activity
// evidence. The first half alone cannot tell a terminal leftover from a service
// launchd is deliberately keeping alive -- the second half separates them,
// because the service always has session writes to show.
//
// It is evaluated here at plan time rather than trusted from the scan: the
// evidence set is read again, so a profile that started working between the scan
// and the signal is refused instead of killed on a stale verdict.
func LooksOrphan(anomaly Anomaly, recentlyActive map[string]bool) bool {
	return anomaly.PPID == 1 && !recentlyActive[anomaly.ProfileID]
}

func findHit(table []trees.Hit, pid int) (trees.Hit, bool) {
	for _, hit := range table {
		if int(hit.PID) == pid {
			return hit, true
		}
	}
	return trees.Hit{}, false
}

// hitIdentity is a table row executable identity: the path when one was recorded,
// the process name otherwise.
//
// Only the basename is compared (SameIdentity), so preferring the path is not
// about matching precision -- it is so a refused comparison can still print both
// candidates for a human to read.
func hitIdentity(hit trees.Hit) string {
	if hit.Path != "" {
		return hit.Path
	}
	return hit.Name
}

// Plan orders the refusals and returns what may be signalled.
//
// Two tables, not one, is the point: Scanned is what the anomaly identity was
// recorded against, Fresh is what the process is now. A pid that changed owner
// in between is refused -- taking down another program whole process tree is far
// worse than missing one real anomaly, which is this block stated bias.
func Plan(in PlanInput) KillPlan {
	var out KillPlan
	// One step per pid: two anomalies can share a descendant (a hung parent and a
	// separately listed child), and signalling it twice is not what a receipt should
	// claim. De-duplication preserves order, because the order IS the kill order and
	// cannot be reshuffled to make de-duplication convenient.
	planned := make(map[int]bool, len(in.Anomalies))
	for _, anomaly := range in.Anomalies {
		label := anomaly.Identity()
		orphan := LooksOrphan(anomaly, in.RecentlyActive)
		if in.Batch && anomaly.Type == AnomalyOrphan {
			// The archive pushes this step without recording it as planned, so the same
			// orphan pid can appear twice when two profiles match it. We record it: the
			// operator names a pid once, and a repeated refusal reads like a duplicate
			// bug in a receipt. Nothing else changes -- neither branch signals, so
			// Signals() is the same either way.
			if planned[anomaly.PID] {
				continue
			}
			planned[anomaly.PID] = true
			out.Steps = append(out.Steps, KillStep{
				PID:      anomaly.PID,
				Identity: anomaly.CommandPath,
				Action:   PlanOrphanNeedsNaming,
				Anomaly:  label,
			})
			continue
		}
		for _, pid := range KillOrder(anomaly.PID, in.Scanned) {
			if planned[pid] {
				continue
			}
			planned[pid] = true
			// The root is verified against the identity the ANOMALY recorded: that is
			// the proof of who we thought we were touching, and it is what the row on
			// screen was built from. A descendant has no anomaly of its own, so it falls
			// back to the scan table -- weaker evidence, same re-check against Fresh.
			expected := anomaly.CommandPath
			if pid != anomaly.PID {
				expected = ""
				if hit, ok := findHit(in.Scanned, pid); ok {
					expected = hitIdentity(hit)
				}
			}
			var action PlanAction
			switch {
			case pid <= MinTargetPID:
				// pid 0 means "any process group" and pid 1 is launchd: neither is ever a
				// target, and this refusal lands before the identity question is even asked.
				action = PlanProtectedPid
			case in.Own[pid]:
				action = PlanOwnProcess
			case expected == "":
				// An unrecorded identity is not "nothing to compare, so let it go": it is
				// "we do not know who this is", and an unverified kill is exactly what this
				// plan exists to prevent.
				action = PlanNoIdentity
			default:
				hit, live := findHit(in.Fresh, pid)
				switch {
				case !live:
					action = PlanGone
				case hit.Zombie:
					// A zombie already exited and holds no work and no session. It keeps the
					// pid, so a bare probe reports it alive and the receipt would read "still
					// running" for a process that is gone.
					action = PlanGone
				case !SameIdentity(expected, hitIdentity(hit)):
					action = PlanPidReused
				case orphan && pid == anomaly.PID:
					action = PlanOrphanNoEvidence
				default:
					action = PlanSignal
				}
			}
			out.Steps = append(out.Steps, KillStep{
				PID:      pid,
				Identity: expected,
				Action:   action,
				Anomaly:  label,
			})
		}
	}
	return out
}
