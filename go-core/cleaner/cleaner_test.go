package cleaner

import (
	"testing"
	"time"

	"agentisland.local/core/agents"
)

func TestProfileMatchesNameAndPath(t *testing.T) {
	profile := agents.AgentProfile{ProcessNames: []string{"Codex", "codex-cli"}, PathContains: []string{"codex"}, PathExcludes: []string{"helper"}}
	if !ProfileMatches(profile, "CODEX", "/Applications/Codex.app/Contents/MacOS/Codex") {
		t.Fatal("expected match")
	}
	if ProfileMatches(profile, "node", "/usr/local/bin/node") || ProfileMatches(profile, "codex", "/tmp/helper/codex") {
		t.Fatal("expected mismatch")
	}
}

func TestTerminateEscalatesAfterGrace(t *testing.T) {
	killed := []int{}
	alive := true
	kill := func(pid, signal int) error {
		killed = append(killed, signal)
		if signal == 9 {
			alive = false
		}
		return nil
	}
	Terminate(4242, kill, func(pid int) bool { return alive }, 60*time.Millisecond)
	if len(killed) != 2 || killed[0] != 15 || killed[1] != 9 {
		t.Fatalf("kills: %v", killed)
	}
}
