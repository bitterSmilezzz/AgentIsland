//go:build darwin && cgo

package main

import (
	"testing"
	"time"

	"agentisland.local/core/agents"
)

// SUP-01: the refusal in front of the terminate button.
//
// The interface tells the user to press this button to reset a hung agent, so every
// branch here is a way the wrong process could be signalled. The defect this
// replaced: the button matched a profile against the sampler snapshot, which is up
// to two seconds old -- exactly the window in which a pid gets reused. clean Plan
// compares two tables for that reason; this path compared one, and an old one.

func terminateProfile() agents.AgentProfile {
	return agents.AgentProfile{ID: "claude", Name: "Claude", ProcessNames: []string{"claude"}}
}

func terminateTable(pid int, name, path string, zombie bool) func() ([]processSample, time.Time) {
	return func() ([]processSample, time.Time) {
		return []processSample{{pid: pid, name: name, path: path, zombie: zombie}}, time.Now()
	}
}

func TestTerminateRefusalNamesEachWayItMustRefuse(t *testing.T) {
	profile := terminateProfile()
	noArgs := func(int) []string { return nil }
	cases := []struct {
		name string
		pid  int
		read func() ([]processSample, time.Time)
		want string
	}{
		{"below the target floor", 1, terminateTable(1, "claude", "/fixture/bin/claude", false), "进程号无效"},
		{"not in the fresh table", 500, func() ([]processSample, time.Time) { return nil, time.Now() }, "未找到该进程"},
		{"already exited", 501, terminateTable(501, "claude", "/fixture/bin/claude", true), "进程已退出"},
		{"a different program on the pid", 502, terminateTable(502, "postgres", "/fixture/bin/postgres", false), "进程与档案不匹配"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := terminateRefusal(profile, c.pid, c.read, noArgs); got != c.want {
				t.Fatalf("refusal = %q, want %q", got, c.want)
			}
		})
	}
}

func TestTerminateRefusalAllowsTheMatchingProcess(t *testing.T) {
	// The one case that must NOT refuse, so a future tightening cannot make the
	// button useless.
	profile := terminateProfile()
	go_args := func(int) []string { return nil }
	if got := terminateRefusal(profile, 503, terminateTable(503, "claude", "/fixture/bin/claude", false), go_args); got != "" {
		t.Fatalf("a matching process must be allowed, got refusal %q", got)
	}
}

func TestTerminateRefusalDoesNotTrustAStaleTable(t *testing.T) {
	// The decision must be made from what read returns now, not from a snapshot
	// taken earlier. A refusal that never consults the fresh table would let a
	// reused pid through.
	profile := terminateProfile()
	reads := 0
	read := func() ([]processSample, time.Time) {
		reads++
		return []processSample{{pid: 504, name: "postgres", path: "/fixture/bin/postgres"}}, time.Now()
	}
	if got := terminateRefusal(profile, 504, read, func(int) []string { return nil }); got != "进程与档案不匹配" {
		t.Fatalf("refusal = %q: the fresh table is what decides", got)
	}
	if reads == 0 {
		t.Fatal("the decision never read the process table")
	}
}

func TestTerminateRefusalSkipsAZombieBeforeMatchingTheProfile(t *testing.T) {
	// Order matters: a zombie whose name still matches must be reported as exited,
	// not as a kill that will be attempted.
	if got := terminateRefusal(terminateProfile(), 505, terminateTable(505, "claude", "/fixture/bin/claude", true), func(int) []string { return nil }); got != "进程已退出" {
		t.Fatalf("refusal = %q, want the exited case", got)
	}
}
