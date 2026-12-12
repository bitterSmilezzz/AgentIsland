//go:build darwin && cgo

package main

import (
	"testing"
	"time"

	"agentisland.local/core/cleaner"
)

// SUP-01 / GW-09: clean's selection rules. These are the decisions that sit
// between "an anomaly exists" and "a signal is sent", so each case is a way the
// wrong process could be selected.

func cleanAnomaly(pid int, kind cleaner.AnomalyType) cleaner.Anomaly {
	return cleaner.Anomaly{PID: pid, PPID: 1, ProfileID: "claude", AgentName: "Claude", CommandPath: "/usr/local/bin/claude", Type: kind}
}
func TestExecuteAndVerifySeparatesAnUnreadableRecheckFromASurvivor(t *testing.T) {
	// "confirmed 0" prints the same number whether the targets survived or the
	// re-check could not read the table at all. The caller has to be able to tell
	// those apart, so the read failure is its own outcome.
	plan := cleaner.KillPlan{Steps: []cleaner.KillStep{{PID: 810, Action: cleaner.PlanSignal}}}
	touched := 0
	terminate := func(int) { touched++ }
	waited := time.Duration(0)
	wait := func(d time.Duration) { waited = d }

	// A surviving target: the table reads fine, the process is still there.
	readSurvivor := func() ([]processSample, time.Time) {
		return []processSample{{pid: 810, name: "claude", path: "/fixture/bin/claude"}}, time.Now()
	}
	result, failed := executeAndVerify(plan, terminate, map[int]uint64{810: 1024}, wait, readSurvivor)
	if failed {
		t.Fatal("a readable table must not be reported as a failed read")
	}
	if len(result.StillRunning) != 1 || len(result.Confirmed) != 0 {
		t.Fatalf("a survivor must be reported as still running: %+v", result)
	}
	if touched != 1 {
		t.Fatalf("the plan signalled %d processes, want 1", touched)
	}
	if waited != time.Duration(cleaner.RecheckDelay)*time.Millisecond {
		t.Fatalf("waited %v, want the declared re-check delay", waited)
	}

	// An unreadable table: same empty-shape result, but it must be reported as an
	// unknown outcome rather than as "everything survived" or as success.
	readNothing := func() ([]processSample, time.Time) { return nil, time.Now() }
	if _, failed := executeAndVerify(plan, terminate, nil, wait, readNothing); !failed {
		t.Fatal("an empty re-check must be reported as an unreadable table")
	}
}

func TestExecuteAndVerifyOnlyVerifiesWhatWasActuallySignalled(t *testing.T) {
	// A refusal never reached a process, so it must not appear in the confirmation
	// count: that would claim a kill that was never attempted.
	plan := cleaner.KillPlan{Steps: []cleaner.KillStep{
		{PID: 820, Action: cleaner.PlanSignal},
		{PID: 821, Action: cleaner.PlanPidReused},
		{PID: 822, Action: cleaner.PlanOrphanNoEvidence},
	}}
	touched := map[int]int{}
	terminate := func(pid int) { touched[pid]++ }
	read := func() ([]processSample, time.Time) {
		return []processSample{{pid: 820, name: "claude", path: "/fixture/bin/claude"}}, time.Now()
	}
	result, failed := executeAndVerify(plan, terminate, map[int]uint64{820: 4096, 821: 4096}, func(time.Duration) {}, read)
	if failed {
		t.Fatal("a readable table must not be reported as a failed read")
	}
	if len(touched) != 1 || touched[820] != 1 {
		t.Fatalf("only the signal step may be touched: %v", touched)
	}
	if len(result.Confirmed) != 0 || len(result.StillRunning) != 1 || result.StillRunning[0] != 820 {
		t.Fatalf("verification = %+v, want only 820 still running", result)
	}
	// The survivor's memory must not be counted as reclaimed.
	if result.ReclaimedMemoryBytes != 0 {
		t.Fatalf("reclaimed %d bytes for a survivor", result.ReclaimedMemoryBytes)
	}
}
