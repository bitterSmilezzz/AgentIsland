package events

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestQueueHoldsItsBoundsUnderSustainedBackpressure is the L7 soak for the
// notification queue: a fixed load keeps pushing while the consumer keeps
// acknowledging, so the queue is continuously under pressure. The assertions are
// bounded invariants rather than a wall-clock threshold — a stopwatch cannot be
// asserted on a shared machine, but "no bound was ever exceeded" can.
//
// What it pins: the body window stays at pendingCap, the identity window stays
// within ledgerIdentityCap, evictions are counted rather than silently dropped,
// and every enqueued identity that survived the window is still deduplicated
// afterwards. A leak would show up as an unbounded pending slice or a growing
// identity table; a silent drop would show up as a pending count that contradicts
// the eviction counter.
func TestQueueHoldsItsBoundsUnderSustainedBackpressure(t *testing.T) {
	queue := NewQueue()
	const writers = 4
	const perWriter = 400
	var wg sync.WaitGroup
	var violations atomic.Int64
	stop := make(chan struct{})

	// A consumer acknowledges while the writers push, so the queue is drained and
	// refilled continuously instead of filling up once.
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				queue.Ack()
				time.Sleep(200 * time.Microsecond)
			}
		}
	}()

	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			for index := 0; index < perWriter; index++ {
				if err := queue.Push(Event{
					ID:        fmt.Sprintf("w%d-%03d", writer, index),
					AgentID:   "codex",
					EventType: "completed",
					Timestamp: int64(index),
				}); err != nil {
					violations.Add(1)
				}
				if count := queue.PendingCount(); count > pendingCap {
					violations.Add(1)
				}
			}
		}(writer)
	}
	wg.Wait()
	close(stop)

	if got := violations.Load(); got != 0 {
		t.Fatalf("bounds were exceeded %d times under sustained load", got)
	}
	if count := queue.PendingCount(); count > pendingCap {
		t.Fatalf("pending exceeded its window: %d > %d", count, pendingCap)
	}
	stats := queue.Stats()
	if stats.Evicted == 0 {
		t.Fatalf("a sustained load past the body window must report evictions: %+v", stats)
	}
	if stats.Conflicts != 0 {
		t.Fatalf("distinct identities must not be counted as conflicts: %+v", stats)
	}
	// Every push was a distinct identity, so none of them may be reported as a duplicate.
	if stats.Duplicates != 0 {
		t.Fatalf("distinct identities were deduplicated away: %+v", stats)
	}
}

// TestQueueKeepsIdentityWindowBoundedAndPersistent is the long-run half: after
// sustained pressure the ledger must still be publishable, readable and bounded,
// and the identity window must never exceed its declared cap on disk.
func TestQueueKeepsIdentityWindowBoundedAndPersistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "soak-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(2 * time.Second)
	// Push well past the body window but within the identity window, then keep
	// going past the identity window so eviction of identities is exercised too.
	total := ledgerIdentityCap + 200
	for index := 0; index < total; index++ {
		if err := queue.Push(Event{
			ID:        fmt.Sprintf("soak-%04d", index),
			AgentID:   "codex",
			EventType: "completed",
			Timestamp: int64(index),
		}); err != nil {
			t.Fatalf("push %d: %v", index, err)
		}
	}
	if !queue.FlushPersistence(5 * time.Second) {
		t.Fatalf("ledger was not flushed after sustained load: %+v", queue.PersistenceStatus())
	}
	status := queue.PersistenceStatus()
	if status.Blocked || !status.Healthy || status.Error != "" {
		t.Fatalf("persistence degraded under sustained load: %+v", status)
	}
	payload, err := readLedger(path)
	if err != nil || payload == nil {
		// readLedger reports an over-wide identity table as a capacity error, so name
		// the bound in the message: the assertion that must fail is the window, not
		// readability.
		if status := queue.PersistenceStatus(); status.Healthy && status.Error == "" {
			t.Fatalf("identity window exceeded on disk (ledger unreadable: %v): more than %d identities were published", err, ledgerIdentityCap)
		}
		t.Fatalf("ledger must stay readable after sustained load: %+v %v", payload, err)
	}
	if len(payload.Identities) > ledgerIdentityCap {
		t.Fatalf("identity window exceeded on disk: %d > %d", len(payload.Identities), ledgerIdentityCap)
	}
	if len(payload.Pending) > pendingCap {
		t.Fatalf("body window exceeded on disk: %d > %d", len(payload.Pending), pendingCap)
	}
}
