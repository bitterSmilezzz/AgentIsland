package cleaner

import (
	"testing"

	"agentisland.local/core/agents"
)

func TestProfileMatchesCommandLineHints(t *testing.T) {
	dim := agents.AgentProfile{ProcessNames: []string{"DimAgent"}, CmdlineHints: []string{"dimcode/cli.js"}}
	if !ProfileMatchesArgv(dim, "node", "/usr/local/bin/node", []string{"node", "/usr/local/lib/node_modules/dimcode/cli.js"}) {
		t.Fatal("hint should match npm CLI")
	}
	if ProfileMatchesArgv(dim, "node", "/usr/local/bin/node", []string{"node", "/tmp/other.js"}) {
		t.Fatal("unrelated script must not match")
	}
	claude := agents.AgentProfile{ProcessNames: []string{"claude"}, CmdlineHints: []string{"@anthropic-ai/claude-code/cli.js"}}
	if !ProfileMatchesArgv(claude, "node", "/usr/bin/node", []string{"node", "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js"}) {
		t.Fatal("claude hint should match")
	}
	nameMiss := agents.AgentProfile{ProcessNames: []string{"DimAgent"}}
	if ProfileMatchesArgv(nameMiss, "ssh-agent", "/usr/sbin/ssh-agent", nil) {
		t.Fatal("ssh-agent must not match")
	}
	excluded := agents.AgentProfile{ProcessNames: []string{"DimAgent"}, PathExcludes: []string{"/System/"}}
	if ProfileMatchesArgv(excluded, "DimAgent", "/System/Library/CoreServices/DimAgent", nil) {
		t.Fatal("path exclude must veto")
	}
}
