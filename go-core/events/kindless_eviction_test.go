package events

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestEvictedKindlessEventLeavesNoIdentityBehind closes the last path by which a
// dropped event could survive as an identity: once its body is evicted from
// latest/pending it is gone from view, so its id must be gone from the ledger
// too. Otherwise a restart would dedupe replays of an event nobody can see.
func TestEvictedKindlessEventLeavesNoIdentityBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	// A kind-less event first, then enough registered events to push its body out
	// of the 64-entry body window.
	if err := queue.Push(Event{ID: "kindless", AgentID: "codex"}); err != nil {
		t.Fatalf("kind-less push: %v", err)
	}
	for index := 0; index < pendingCap+4; index++ {
		if err := queue.Push(Event{ID: fmt.Sprintf("e-%03d", index), AgentID: "codex", EventType: "completed"}); err != nil {
			t.Fatalf("push %d: %v", index, err)
		}
	}
	if stats := queue.Stats(); stats.Evicted == 0 {
		t.Fatalf("expected the kind-less body to be evicted: %+v", stats)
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
	if err := reopened.Push(Event{ID: "kindless", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if stats := reopened.Stats(); stats.Duplicates != 0 {
		t.Fatalf("an evicted kind-less event must not leave an identity behind: %+v", stats)
	}
}
