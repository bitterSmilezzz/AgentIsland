package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agentisland.local/core/internal/schedule"
	"agentisland.local/core/managedrun"
	"agentisland.local/core/taskexec"
)

// runDaemon is the opt-in resident scheduler. It holds the runner lock for
// its lifetime, so a second instance exits instead of double-scheduling.
func runDaemon(path string, nowMS int64, taskCommands string) int {
	if nowMS == 0 {
		nowMS = time.Now().UnixMilli()
	}
	store, err := schedule.OpenStore(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	managedDir := filepath.Join(filepath.Dir(path), "managed-run")
	if outcome, err := managedrun.RecoverOnStartupAt(managedDir, nowMS); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	} else if len(outcome.Reclaimed) > 0 {
		fmt.Fprintf(os.Stderr, "managed-run: reclaimed %d run(s) on startup\n", len(outcome.Reclaimed))
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	stopped := false
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	var executor schedule.Executor = schedule.NoExecutor{}
	if taskCommands != "" {
		// Explicit opt-in: the user named a command table (方案 B, 2026-12-16 授权).
		// Without it the daemon keeps NoExecutor and never executes anything.
		executor = taskexec.NewExecutor(taskCommands, filepath.Join(filepath.Dir(taskCommands), "task-exec-audit.jsonl"))
		fmt.Fprintln(os.Stderr, "schedule: task command executor enabled")
	}
	err = schedule.RunLoop(store, executor, time.Local,
		func() int64 { return time.Now().UnixMilli() },
		func(d time.Duration) {
			select {
			case <-stop:
				stopped = true
			case <-time.After(d):
			}
		},
		func() bool { return stopped },
		func(event schedule.Event) {
			if event.Kind == schedule.EventError {
				enc.Encode(map[string]any{"event": "error", "message": event.Err.Error()})
				return
			}
			enc.Encode(map[string]any{"event": "tick", "fired": len(event.Fired)})
		})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
