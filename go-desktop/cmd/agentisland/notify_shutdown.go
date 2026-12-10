package main

import (
	"log"
	"time"

	"agentisland.local/core/events"
	"agentisland.local/desktop/internal/uiassets"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// shutdownFlushTimeout is the bound docs/spec/通知入站账本设计.md requires for
// the graceful path: the exit may wait for the ledger to reach disk, but never
// without a limit. Wails runs OnShutdown on the main thread and blocks the quit
// until it returns, so an unbounded wait here would be an application that
// refuses to quit — a worse outcome than losing the last snapshot.
const shutdownFlushTimeout = 2 * time.Second

// closeNotifyLedger performs the graceful shutdown of the notification ledger.
//
// ClosePersistence (not FlushPersistence) is the right call: it tells the
// worker to stop accepting further snapshots and waits for the one already
// given to it, so nothing can be appended after the final write. Flush alone
// leaves persistence live, and a late sampler tick would then publish a second
// snapshot while the process is already tearing down.
//
// The queue is nil-safe: EnablingPersistence is skipped for demo/motion runs and
// a future caller may hand us a nil queue. Waiting on a nil ledger would block
// the main thread for the full timeout on every quit, so absence returns at once.
func closeNotifyLedger(queue *events.Queue) bool {
	if queue == nil {
		return true
	}
	if !queue.ClosePersistence(shutdownFlushTimeout) {
		// A timeout is reported, not repaired: the ledger's own status already
		// distinguishes "written" from "attempted", and the recovered file keeps
		// the previous snapshot. Saying nothing would let the next start read a
		// stale queue and no one would know why.
		log.Printf("notification ledger did not flush before shutdown: %+v", queue.PersistenceStatus())
		return false
	}
	return true
}

// notifyLedgerShutdown returns the OnShutdown hook the windowed application
// registers. It is a separate function so the wiring itself is testable: the
// defect this closes was not a wrong flush, it was that nothing was registered
// at all, and only a test of the constructed options can catch that.
func notifyLedgerShutdown(queue *events.Queue) func() {
	return func() { closeNotifyLedger(queue) }
}

// desktopApplicationOptions builds the options the windowed process runs with.
//
// The ledger's graceful path lives here rather than next to main's other setup
// because Options.OnShutdown is the only exit hook Wails guarantees to call
// before the process goes away: on darwin AppKit's applicationShouldTerminate:
// reaches cleanup(), which runs the registered shutdown tasks on the main
// thread and waits for them. Leaving it unset is what shipped, and the ledger
// was then only ever saved by the asynchronous worker.
func desktopApplicationOptions(api *uiassets.API, queue *events.Queue) application.Options {
	return application.Options{
		Name:        "AgentIsland",
		Description: "Agent 会话灵动岛监控器",
		Assets:      application.AssetOptions{Handler: uiassets.Handler(api)},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		OnShutdown: notifyLedgerShutdown(queue),
	}
}
