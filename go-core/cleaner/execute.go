package cleaner

import "agentisland.local/core/trees"

// SUP-01: execution and verification. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/cleaner.rs (execute / verify).
//
// "Sent a signal" and "the process is gone" are two different facts, and the
// receipt must not merge them. Execute reports what it signalled; Verify reports
// what actually exited afterwards, and only those contribute to the memory it
// counts as reclaimed -- including a process that is still running would report
// a number that is too large by construction.

// RecheckDelay is how long Verify waits before reading the table again. It has to
// cover Terminate's SIGTERM grace plus its SIGKILL escalation, or a process that
// is on its way down would be reported as still running.
const RecheckDelay = 800 // milliseconds

// Execute sends signals for the steps that permit one and returns their pids.
//
// It takes the terminate function instead of calling Terminate directly so a test
// can prove exactly which pids were touched without signalling anything. A step
// whose action refuses is never passed to it.
func Execute(plan KillPlan, terminate func(pid int)) []int {
	var signalled []int
	for _, step := range plan.Steps {
		if !step.Action.Signals() {
			continue
		}
		terminate(step.PID)
		signalled = append(signalled, step.PID)
	}
	return signalled
}

// CleanVerification is what a run can honestly claim afterwards.
type CleanVerification struct {
	Confirmed    []int
	StillRunning []int
	// ReclaimedMemoryBytes counts only the processes confirmed gone.
	ReclaimedMemoryBytes uint64
}

// Verify compares the signalled pids with a table read after the signal.
//
// The table is a parameter rather than something this function reads: the same
// rule then holds in a test and in the receipt, and only the caller decides when
// "later" is. A zombie counts as gone, which is IsAlive's rule, so a process that
// exited and was not yet collected is confirmation rather than a failure.
func Verify(table []trees.Hit, signalled []KillStep, memory map[int]uint64) CleanVerification {
	var out CleanVerification
	for _, step := range signalled {
		if step.PID <= MinTargetPID {
			continue
		}
		if IsAlive(table, step.PID) {
			out.StillRunning = append(out.StillRunning, step.PID)
			continue
		}
		out.Confirmed = append(out.Confirmed, step.PID)
		out.ReclaimedMemoryBytes += memory[step.PID]
	}
	return out
}

// SignalledSteps is the subset of a plan that actually sends a signal. The
// receipt is built from these, not from every step: a refusal never reached a
// process, so counting it as "signalled" would overstate what happened.
func (p KillPlan) SignalledSteps() []KillStep {
	var out []KillStep
	for _, step := range p.Steps {
		if step.Action.Signals() {
			out = append(out, step)
		}
	}
	return out
}
