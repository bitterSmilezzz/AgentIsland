package main

import (
	"io"
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/plan"
)

// claudePlanRoot is the private directory the receiver owns.
func claudePlanRoot() string {
	return plan.DefaultReceiverRoot()
}

// runClaudePlanHook implements the --claude-plan-hook collector command. It
// must run before settings, engine, UI or logger initialization.
func runClaudePlanHook() int {
	body, err := io.ReadAll(io.LimitReader(os.Stdin, plan.MaxFrame+1))
	if err != nil || len(body) == 0 || len(body) > plan.MaxFrame {
		return 1
	}
	if err := plan.SendFrame(filepath.Join(claudePlanRoot(), "receiver.sock"), body, 2*time.Second); err != nil {
		return 1
	}
	return 0
}
