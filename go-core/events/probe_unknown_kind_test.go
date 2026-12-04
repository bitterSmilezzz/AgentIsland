package events

import (
	"path/filepath"
	"testing"
	"time"
)

// TestUnregisteredKindIsRefusedWithoutPoisoningTheLedger pins the boundary that
// used to be silent: storedEventFrom normalized EventType and ignored the ok, so an
// unregistered kind was persisted as an empty string and the next start read the
// whole ledger back as invalid, staying blocked forever.
func TestUnregisteredKindIsRefusedWithoutPoisoningTheLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(time.Second)
	if err := queue.Push(Event{ID: "known", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Event{ID: "unknown", AgentID: "codex", EventType: "futureKind"}); err == nil {
		t.Fatal("an unregistered event kind must be refused")
	}
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	if status := queue.PersistenceStatus(); status.Blocked || !status.Healthy {
		t.Fatalf("refusing a kind must not disturb persistence: %+v", status)
	}

	reopened := NewQueue()
	defer reopened.ClosePersistence(time.Second)
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatalf("the ledger must still be readable: %v", err)
	}
	head, pending, _ := reopened.Snapshot()
	if restored := reopened.RestoredCount(); restored != 1 || pending != 0 || head == nil || head.ID != "known" || head.EventType != "completed" {
		t.Fatalf("only the registered event may survive: head=%+v pending=%d restored=%d", head, pending, restored)
	}
	if status := reopened.PersistenceStatus(); status.Blocked {
		t.Fatalf("reopened ledger must not be blocked: %+v", status)
	}
}

// TestKindlessEventIsNotPersistedButKeepsTheLedgerHealthy covers the other half of
// the same hole. The on-disk event_type is a whitelist (docs/spec/通知入站账本设计.md),
// so a push without a kind is legitimate in memory but must not be projected into
// the ledger — writing it as an empty string used to brick the file on restart.
func TestKindlessEventIsNotPersistedButKeepsTheLedgerHealthy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Event{ID: "plain", AgentID: "codex"}); err != nil {
		t.Fatalf("a push without a kind must stay valid: %v", err)
	}
	if err := queue.Push(Event{ID: "alias", AgentID: "codex", EventType: "cost_spike"}); err != nil {
		t.Fatalf("a registered alias must be accepted: %v", err)
	}
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	queue.ClosePersistence(time.Second)

	reopened := NewQueue()
	defer reopened.ClosePersistence(time.Second)
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatalf("an empty kind must not poison the ledger: %v", err)
	}
	if restored := reopened.RestoredCount(); restored != 1 {
		t.Fatalf("restored %d events, want only the registered one", restored)
	}
	head, _, _ := reopened.Snapshot()
	if head == nil || head.EventType != "costSpike" {
		t.Fatalf("the registered alias must be the surviving event: %+v", head)
	}
	if status := reopened.PersistenceStatus(); status.Blocked {
		t.Fatalf("a kind-less push must not block persistence: %+v", status)
	}
	// Its identity must not outlive it either: a known-but-invisible event would
	// have its replays counted as duplicates while nothing is ever shown.
	if err := reopened.Push(Event{ID: "plain", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatalf("push after restart: %v", err)
	}
	if stats := reopened.Stats(); stats.Duplicates != 0 {
		t.Fatalf("a dropped event must not be remembered as seen: %+v", stats)
	}
}
