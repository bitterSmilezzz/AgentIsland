package cleaner

import (
	"time"

	"agentisland.local/core/agents"
)

const MinTargetPID = 100

// ProfileMatches is the simplified Rust procmon check: the process name must be
// one of the profile names, and the executable path must satisfy the profile
// path contains/excludes rules.
func ProfileMatches(profile agents.AgentProfile, name, path string) bool {
	return ProfileMatchesArgv(profile, name, path, nil)
}

// Terminate sends SIGTERM, waits the grace window for the process to disappear,
// then escalates to SIGKILL. The injected functions keep it testable without
// touching real processes.
func Terminate(pid int, kill func(int, int) error, alive func(int) bool, grace time.Duration) {
	_ = kill(pid, 15)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		_ = kill(pid, 9)
	}
}
