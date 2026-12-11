package cleaner

import (
	"fmt"
	"slices"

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
	// PlanParentChanged: the fresh process has left the scanned tree.
	PlanParentChanged PlanAction = "parent_changed"
	// PlanNoIdentity: no executable identity was recorded, so nothing can be checked.
	PlanNoIdentity PlanAction = "no_identity"
	// PlanGone: the process is already absent, or is a zombie.
	PlanGone PlanAction = "gone"
	// PlanProtectedPid: pid at or below MinTargetPID (kill(2) would take a process group).
	PlanProtectedPid PlanAction = "protected_pid"
	// PlanOwnProcess: this build or one of its ancestors.
	PlanOwnProcess PlanAction = "own_process"
	// PlanOrphanNoEvidence: the fresh evidence does not confirm an inactive orphan.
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
	case PlanParentChanged:
		return "跳过：进程已离开原进程树"
	case PlanNoIdentity:
		return "跳过：没记到可执行身份，无法复核"
	case PlanGone:
		return "跳过：进程已不在"
	case PlanProtectedPid:
		return "跳过：受保护的 PID"
	case PlanOwnProcess:
		return "跳过：这是本进程或它的上级"
	case PlanOrphanNoEvidence:
		return "跳过：无法确认进程已脱离会话且会话静默"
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

// PlanInput holds the original scan and the observations made before planning.
type PlanInput struct {
	Anomalies []Anomaly
	Scanned   []trees.Hit
	Fresh     []trees.Hit
	// Own includes the caller and its ancestor PIDs.
	Own map[int]bool
	// Activity is keyed by profile ID. Missing entries are unknown.
	Activity map[string]SessionActivity
	// Batch is a run with no named targets.
	Batch bool
}

// Plan builds a preview in child-before-parent order. A refused root cannot
// authorize any of its descendants. Refusals also apply when a PID appears in
// another anomaly's tree or is named by more than one profile.
func Plan(in PlanInput) KillPlan {
	var out KillPlan
	roots := make(map[int]KillStep, len(in.Anomalies))
	for _, anomaly := range in.Anomalies {
		pid := anomaly.PID
		step := KillStep{PID: pid, Identity: anomaly.CommandPath, Anomaly: anomaly.Identity()}
		fresh, found := findHit(in.Fresh, pid)
		step.Action = targetAction(pid, step.Identity, fresh, found, in.Own)
		if step.Action == PlanSignal && int(fresh.PPID) != anomaly.PPID {
			step.Action = PlanParentChanged
		}
		if step.Action == PlanSignal && anomaly.Type == AnomalyOrphan {
			switch {
			case in.Batch:
				step.Action = PlanOrphanNeedsNaming
			case fresh.PPID != 1 || in.Activity[anomaly.ProfileID] != ActivityInactive:
				step.Action = PlanOrphanNoEvidence
			}
		}
		if previous, exists := roots[pid]; !exists || (previous.Action.Signals() && !step.Action.Signals()) {
			roots[pid] = step
		}
	}
	planned := make(map[int]bool, len(roots))
	for _, anomaly := range in.Anomalies {
		root := roots[anomaly.PID]
		if planned[root.PID] {
			continue
		}
		if root.Action.Signals() {
			for _, step := range descendantSteps(root, in, roots) {
				if !planned[step.PID] {
					out.Steps = append(out.Steps, step)
					planned[step.PID] = true
				}
			}
		}
		out.Steps = append(out.Steps, root)
		planned[root.PID] = true
	}
	return out
}

// Walk parent-first to confirm every link to the root, then emit in kill order.
func descendantSteps(root KillStep, in PlanInput, roots map[int]KillStep) []KillStep {
	order := KillOrder(root.PID, in.Scanned)
	approved := map[int]bool{root.PID: true}
	var steps []KillStep
	for i := len(order) - 2; i >= 0; i-- {
		pid := order[i]
		scan, _ := findHit(in.Scanned, pid)
		if !approved[int(scan.PPID)] {
			continue
		}
		if named, exists := roots[pid]; exists && !named.Action.Signals() {
			steps = append(steps, named)
			continue
		}
		fresh, found := findHit(in.Fresh, pid)
		expected := hitIdentity(scan)
		action := targetAction(pid, expected, fresh, found, in.Own)
		if action == PlanSignal && fresh.PPID != scan.PPID {
			action = PlanParentChanged
		}
		approved[pid] = action.Signals()
		steps = append(steps, KillStep{PID: pid, Identity: expected, Action: action, Anomaly: root.Anomaly})
	}
	slices.Reverse(steps)
	return steps
}

func targetAction(pid int, expected string, fresh trees.Hit, found bool, own map[int]bool) PlanAction {
	switch {
	case pid <= MinTargetPID:
		return PlanProtectedPid
	case own[pid]:
		return PlanOwnProcess
	case expected == "":
		return PlanNoIdentity
	case !found || fresh.Zombie:
		return PlanGone
	case !SameIdentity(expected, hitIdentity(fresh)):
		return PlanPidReused
	default:
		return PlanSignal
	}
}

func findHit(table []trees.Hit, pid int) (trees.Hit, bool) {
	for _, hit := range table {
		if int(hit.PID) == pid {
			return hit, true
		}
	}
	return trees.Hit{}, false
}

func hitIdentity(hit trees.Hit) string {
	if hit.Path != "" {
		return hit.Path
	}
	return hit.Name
}
