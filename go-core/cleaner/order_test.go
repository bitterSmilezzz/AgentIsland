package cleaner

import (
	"testing"

	"agentisland.local/core/trees"
)

// SUP-01: identity re-check and kill ordering. Both answer questions that decide
// whether a signal is safe to send, so each case below is a way it could go wrong.

func TestSameIdentityComparesBasenamesNotFullPaths(t *testing.T) {
	// The scan and the re-check can report the same executable under two path
	// shapes; a full-path comparison would then refuse a legitimate kill.
	if !SameIdentity("/usr/local/bin/P", "/opt/homebrew/bin/P") {
		t.Fatal("two recordings of the same basename must compare equal")
	}
	if !SameIdentity("/usr/local/bin/P", "P") {
		t.Fatal("a bare name is the same identity as its path")
	}
	if !SameIdentity("/usr/local/bin/p", "/usr/local/bin/P") {
		t.Fatal("case alone must not refuse a kill")
	}
	// A different basename is a different program: this is the pid-reuse guard.
	if SameIdentity("/usr/local/bin/P", "/usr/local/bin/Other") {
		t.Fatal("a different executable must not compare equal")
	}
	// An empty identity is not a wildcard -- the whole point of recording one.
	if SameIdentity("", "/usr/local/bin/P") || SameIdentity("/usr/local/bin/P", "") {
		t.Fatal("an empty identity must never compare equal")
	}
	// Two empty identities are also not a match: without this case, an
	// implementation that skipped the emptiness check entirely would still pass
	// the two cases above, because baseName("") is "".
	if SameIdentity("", "") {
		t.Fatal("two empty identities must not compare equal")
	}
}

func TestKillOrderTakesDescendantsBeforeTheirParents(t *testing.T) {
	// 500 -> {501, 502}, 501 -> {503}. The order must be depth-first reversed,
	// with the root last: killing 500 first would orphan 501 and 502 to launchd,
	// and nothing afterwards could prove whose they were.
	table := []trees.Hit{
		{PID: 500, PPID: 300, Name: "P", Path: "/usr/local/bin/P"},
		{PID: 501, PPID: 500, Name: "P", Path: "/usr/local/bin/P"},
		{PID: 502, PPID: 500, Name: "P", Path: "/usr/local/bin/P"},
		{PID: 503, PPID: 501, Name: "P", Path: "/usr/local/bin/P"},
	}
	order := KillOrder(500, table)
	if len(order) != 4 {
		t.Fatalf("every process in the tree must appear once: %v", order)
	}
	if order[len(order)-1] != 500 {
		t.Fatalf("the root must be killed last, got %v", order)
	}
	// 503 is a child of 501, so it must come before 501.
	position := map[int]int{}
	for i, pid := range order {
		position[pid] = i
	}
	if position[503] > position[501] {
		t.Fatalf("a grandchild must precede its parent: %v", order)
	}
	if position[501] > position[500] || position[502] > position[500] {
		t.Fatalf("children must precede the root: %v", order)
	}
}

func TestKillOrderRefusesRootZero(t *testing.T) {
	// pid 0 means "any process group" to kill(2). It is never a target.
	if order := KillOrder(0, []trees.Hit{{PID: 0, PPID: 1}}); len(order) != 0 {
		t.Fatalf("root 0 must produce no plan, got %v", order)
	}
}

func TestKillOrderOnALoneProcessIsJustThatProcess(t *testing.T) {
	table := []trees.Hit{{PID: 700, PPID: 1, Name: "P", Path: "/usr/local/bin/P"}}
	if order := KillOrder(700, table); len(order) != 1 || order[0] != 700 {
		t.Fatalf("a lone process: %v", order)
	}
}

func TestIsAliveTreatsAZombieAsGone(t *testing.T) {
	// A zombie has already exited. Reporting it as alive would turn "already dead"
	// into "the kill did not work", which is the wrong story for an operator.
	table := []trees.Hit{
		{PID: 800, PPID: 1, Name: "P", Path: "/usr/local/bin/P"},
		{PID: 801, PPID: 1, Name: "P", Path: "/usr/local/bin/P", Zombie: true},
	}
	if !IsAlive(table, 800) {
		t.Fatal("a running process must be reported alive")
	}
	if IsAlive(table, 801) {
		t.Fatal("a zombie must be reported gone")
	}
}

func TestIsAliveDisappearsWithTheProcess(t *testing.T) {
	// Absent from the table means gone, not unknown: the table is this build's
	// own snapshot, and a pid it no longer lists cannot be signalled by it.
	table := []trees.Hit{{PID: 900, PPID: 1, Name: "P", Path: "/usr/local/bin/P"}}
	if IsAlive(table, 901) {
		t.Fatal("a pid outside the table must not be reported alive")
	}
	if IsAlive(nil, 900) {
		t.Fatal("an empty table must report nothing alive")
	}
}
