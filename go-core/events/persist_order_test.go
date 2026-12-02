package events

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// TestSaveLedgerRejectsAStaleSnapshot pins that a ledger snapshot taken earlier
// cannot overwrite a newer one.
//
// The bug it pins: saveLedger took the payload snapshot and published it in two
// separate critical sections, so two concurrent saves could publish in the
// opposite order of their snapshots — the older queue state landed last, an
// event vanished from the ledger file, and the flush still reported success
// because the generation counter had moved on.
//
// The hook forces exactly that interleaving: the first save is held between its
// snapshot and its publish, a second save (one event later in the queue)
// publishes first, and the held one is released afterwards. The file must hold
// the newer snapshot.
func TestSaveLedgerRejectsAStaleSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(2 * time.Second)
	if err := queue.Push(Event{ID: "event-01", AgentID: "codex", EventType: "completed", Timestamp: 1}); err != nil {
		t.Fatal(err)
	}

	snapshotTaken := make(chan struct{})
	release := make(chan struct{})
	// Only the first save blocks. A sync.Once would not do: its second caller
	// waits for the first to finish, which is exactly the deadlock this test
	// is trying to stage.
	var calls int32
	saveSnapshotHook = func() {
		if atomic.AddInt32(&calls, 1) != 1 {
			return
		}
		close(snapshotTaken)
		<-release
	}
	defer func() { saveSnapshotHook = nil }()

	held := make(chan struct{})
	go func() {
		defer close(held)
		queue.saveLedger()
	}()
	<-snapshotTaken

	// One more event arrives, so the queue's own save takes the newer snapshot
	// and publishes it while the held one is still waiting.
	if err := queue.Push(Event{ID: "event-02", AgentID: "codex", EventType: "completed", Timestamp: 2}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-held
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	payload, err := readLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if payload == nil {
		t.Fatal("ledger file is missing")
	}
	if len(payload.Pending) != 2 {
		t.Fatalf("ledger holds %d events, want 2: a stale snapshot overwrote the newer one", len(payload.Pending))
	}
}
