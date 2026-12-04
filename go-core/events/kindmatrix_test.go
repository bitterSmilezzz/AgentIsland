package events

import (
	"path/filepath"
	"testing"
	"time"
)

// TestEveryRegisteredKindSurvivesTheLedger walks the eight kinds the queue
// registers. The requirement names 完成、确认、提问、失败、审查、调度、Chief消息与分配;
// costSpike is an implementation kind (the cost-spike alert), not a requirement
// category. Before this test only completed and attention appeared in any case,
// and those only incidentally, so "every kind can be enqueued and restored" had
// no per-kind assertion. Each case uses its own ledger so one kind cannot answer
// for another.
func TestEveryRegisteredKindSurvivesTheLedger(t *testing.T) {
	for _, kind := range []string{"completed", "attention", "question", "failure", "review", "schedule", "chief", "costSpike"} {
		kind := kind
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notify-ledger.json")
			queue := NewQueue()
			if err := queue.EnablePersistence(path); err != nil {
				t.Fatal(err)
			}
			if err := queue.Push(Event{ID: "one", AgentID: "codex", EventType: kind, Timestamp: 1}); err != nil {
				t.Fatalf("%s must be accepted: %v", kind, err)
			}
			if !queue.FlushPersistence(2 * time.Second) {
				t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
			}
			queue.ClosePersistence(time.Second)

			reopened := NewQueue()
			defer reopened.ClosePersistence(time.Second)
			if err := reopened.EnablePersistence(path); err != nil {
				t.Fatalf("ledger must stay readable: %v", err)
			}
			if restored := reopened.RestoredCount(); restored != 1 {
				t.Fatalf("restored %d events, want 1", restored)
			}
			head, pending, _ := reopened.Snapshot()
			if head == nil || head.EventType != kind || pending != 0 {
				t.Fatalf("%s must come back unchanged: head=%+v pending=%d", kind, head, pending)
			}
		})
	}
}
