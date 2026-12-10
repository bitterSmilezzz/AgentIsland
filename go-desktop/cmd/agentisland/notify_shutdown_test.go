package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/events"
	"agentisland.local/desktop/internal/uiassets"
)

// TestDesktopOptionsCloseTheLedgerOnExit is the anchor for the graceful path.
//
// The defect it pins is an absence, not a wrong value: the windowed process
// enabled notification persistence and never closed it, so the ledger was only
// ever saved by the asynchronous worker and the exit path had no bounded flush
// at all. Asserting the hook exists is therefore the point — a test of the
// helper alone passed while the process registered nothing.
func TestDesktopOptionsCloseTheLedgerOnExit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := events.NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(events.Event{ID: "exit-01", AgentID: "codex", EventType: "completed", Timestamp: 1}); err != nil {
		t.Fatal(err)
	}
	// The worker is not given time to publish before the hook runs: the hook has
	// to finish the write itself. Waiting first would let a hook that does
	// nothing still look correct.
	options := desktopApplicationOptions(&uiassets.API{TaskEvents: queue}, queue)
	if options.OnShutdown == nil {
		t.Fatal("the application options register no shutdown hook: the ledger is never closed on exit")
	}
	before := queue.PersistenceStatus().SavedGeneration

	options.OnShutdown()

	pending := readPendingForTest(t, path)
	if !pendingHas(pending, "exit-01", "completed") {
		t.Fatalf("the event pushed before exit is not on disk: %v", pending)
	}
	status := queue.PersistenceStatus()
	if status.SavedGeneration <= before || status.SavedGeneration != status.Generation {
		t.Fatalf("shutdown did not publish the last snapshot: %+v", status)
	}
	if status.Pending {
		t.Fatalf("shutdown returned with a snapshot still pending: %+v", status)
	}
}

// TestShutdownClosesInsteadOfOnlyFlushing pins the difference between the two
// available calls, which is not cosmetic. FlushPersistence waits for the
// snapshot already handed to the worker and leaves persistence live, so a late
// producer can still enqueue and publish while the process is tearing down.
// ClosePersistence sets stopping first, and the write boundary refuses further
// snapshots. An event pushed after the hook must therefore never reach the file.
//
// Replacing ClosePersistence with FlushPersistence compiles and keeps every
// other assertion green; only this one goes red, because the late event lands.
func TestShutdownClosesInsteadOfOnlyFlushing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := events.NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(events.Event{ID: "before-exit", AgentID: "codex", EventType: "attention", Timestamp: 1}); err != nil {
		t.Fatal(err)
	}
	closeNotifyLedger(queue)

	// A refused push is not the failure being tested: the queue may legitimately
	// accept the event into memory. What must not happen is that event reaching
	// the ledger after shutdown.
	if err := queue.Push(events.Event{ID: "after-exit", AgentID: "codex", EventType: "attention", Timestamp: 2}); err != nil {
		t.Logf("push after shutdown refused: %v", err)
	}
	// Poll instead of sleeping once: a live worker publishes within milliseconds,
	// so watching the file for a bounded window distinguishes "never written" from
	// "not written yet" without depending on one scheduling moment.
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		if pendingHas(readPendingForTest(t, path), "after-exit", "attention") {
			t.Fatal("an event accepted after shutdown reached the ledger: persistence was flushed but not closed")
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !pendingHas(readPendingForTest(t, path), "before-exit", "attention") {
		t.Fatalf("the pre-shutdown event is missing from the ledger: %v", readPendingForTest(t, path))
	}
}

// TestShutdownWithoutAPersistentQueueDoesNotBlock keeps a demo or motion run
// from paying the timeout on every quit. ClosePersistence returns at once when
// nothing enabled persistence, so a hang here would mean the guard reads the
// wrong condition.
func TestShutdownWithoutAPersistentQueueDoesNotBlock(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		closeNotifyLedger(events.NewQueue())
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked on a queue that never enabled persistence")
	}
}

// TestShutdownHookIsNilSafe covers the other absence: a caller with no queue at
// all. The queue's own timeout cannot bound waiting on nothing, so the guard has
// to be the absence itself. The call is direct rather than wrapped in a goroutine
// on purpose: dereferencing nil panics, and a panic belongs to this test, not to
// a background goroutine that reports a naked process crash.
func TestShutdownHookIsNilSafe(t *testing.T) {
	if !closeNotifyLedger(nil) {
		t.Fatal("a nil queue must report success: there is nothing to flush")
	}
}

func pendingHas(pending []map[string]any, id, kind string) bool {
	for _, entry := range pending {
		if entry["id"] == id && entry["event_type"] == kind {
			return true
		}
	}
	return false
}

// readPendingForTest reads the raw pending entries rather than going through the
// package's own reader: the question is what landed on disk, and that reader
// turns a corrupt file into one error that says nothing about which events made
// it. A missing file means nothing was written, which is an empty list, not an
// unreadable one — the difference between those two is what the exit hook is
// judged on.
func readPendingForTest(t *testing.T, path string) []map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("ledger unreadable after shutdown: %v", err)
	}
	var payload struct {
		Pending []map[string]any `json:"pending"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("ledger is not json after shutdown: %v", err)
	}
	return payload.Pending
}
