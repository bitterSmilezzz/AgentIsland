//go:build darwin && cgo

package main

import (
	"testing"

	"agentisland.local/core/cleaner"
	"agentisland.local/core/trees"
)

// SUP-01: the rule behind the alive probe the cleanup paths use.
//
// The bug: the CLI and the terminate button both asked kill(pid, 0), and a process
// that exited stays a zombie until its parent collects it -- a zombie answers that
// probe with success. The result was a grace window and a SIGKILL spent on a
// process already dead, followed by the receipt "已发送终止信号，进程仍在运行" for a
// kill that worked.
//
// The decision is asserted here rather than through a live zombie: a Go test file
// cannot use cgo, so a rule written inside the C call could only be re-checked by
// calling the same C function. The two states macOS reports for an exited process
// are pinned directly instead.

func TestAliveFromStateCallsAnExitedProcessGone(t *testing.T) {
	// -1 is what proc_pidinfo answers for a zombie on macOS: the process is gone
	// and the call can no longer describe it. Treating that as "alive" is exactly
	// the raw kill(0) behaviour this replaces.
	if aliveFromState(-1) {
		t.Fatal("a state the kernel cannot classify must not count as running")
	}
	// 5 is SZOMB: exited, waiting to be collected. It holds no work and no session.
	if aliveFromState(zombiedStatus) {
		t.Fatal("a zombie must count as gone: the raw probe is what this replaces")
	}
}

func TestAliveFromStateKeepsLiveProcessesLive(t *testing.T) {
	// Any other status is a process that exists and has not exited. 1 (SIDL) and 2
	// (SRUN) are the ordinary cases; the rule must not special-case them.
	for _, state := range []int{1, 2, 3, 4} {
		if !aliveFromState(state) {
			t.Fatalf("state %d is a live process and must not be reported gone", state)
		}
	}
}

func TestCleanerIsAliveAgreesWithTheProbeOnAZombie(t *testing.T) {
	// Two layers read the same fact; if they disagreed, the CLI and the merge would
	// describe a dead process differently.
	table := []trees.Hit{{PID: 4242, Zombie: true}}
	if cleaner.IsAlive(table, 4242) {
		t.Fatal("cleaner.IsAlive calls a zombie alive")
	}
	if aliveFromState(zombiedStatus) {
		t.Fatal("aliveFromState calls a zombie alive")
	}
}

func TestProcessIsAliveRefusesPidsItCannotClassify(t *testing.T) {
	// A pid that no longer exists must not be reported alive, and neither must a
	// nonsense pid: signalling either would be a guess.
	for _, pid := range []int{0, -1, 1 << 30} {
		if processIsAlive(pid) {
			t.Fatalf("pid %d must not be reported as a live signal target", pid)
		}
	}
}
