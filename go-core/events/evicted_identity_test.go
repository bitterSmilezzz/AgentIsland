package events

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestEvictedBodiesKeepTheirIdentitiesAcrossRestart pins 正文淘汰 ≠ 身份遗忘
// (docs/spec/通知入站账本设计.md): the body window is 64, the identity window is
// 1024, and dropping a body must not forget the identity — otherwise an evicted
// event comes back to life as a new event on the next start.
func TestEvictedBodiesKeepTheirIdentitiesAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	// Push past the body window so the earliest events are evicted from pending
	// while their identities stay inside the identity window.
	total := pendingCap + 8
	for index := 0; index < total; index++ {
		if err := queue.Push(Event{ID: fmt.Sprintf("e-%03d", index), AgentID: "codex", EventType: "completed", Timestamp: int64(index)}); err != nil {
			t.Fatalf("push %d: %v", index, err)
		}
	}
	if stats := queue.Stats(); stats.Evicted == 0 {
		t.Fatalf("expected evictions past the body window: %+v", stats)
	}
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	queue.ClosePersistence(time.Second)

	reopened := NewQueue()
	defer reopened.ClosePersistence(time.Second)
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatalf("ledger must be readable: %v", err)
	}
	// The oldest event lost its body but keeps its identity: replaying it must be
	// counted as a duplicate rather than enqueued again.
	if err := reopened.Push(Event{ID: "e-000", AgentID: "codex", EventType: "completed", Timestamp: 0}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if stats := reopened.Stats(); stats.Duplicates != 1 {
		t.Fatalf("an evicted event must keep its identity across restart: %+v", stats)
	}
}
