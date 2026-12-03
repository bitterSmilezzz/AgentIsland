package events

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestIdentityCapIsOneDeclaredLimit pins that the identity table is bounded by
// one number, used both when evicting during enqueue and when validating a
// restored ledger.
//
// The bug it pins: the eviction path compared against a bare 1024 while the
// restore path compared against ledgerIdentityCap. Two spellings of the same
// limit drift silently — raise only the constant and a ledger the writer still
// produces becomes one the reader rejects as oversized (or the reverse, and the
// table grows past what restore will accept).
//
// The assertion is on how many identities survive after pushing twice the cap,
// not on "at most the cap": reading that bound from the same constant in both
// places would make "at most" true for any value at all, which is exactly the
// mutation this test has to refuse.
func TestIdentityCapIsOneDeclaredLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(2 * time.Second)

	// Push twice the cap so eviction has to run many times.
	over := ledgerIdentityCap * 2
	for i := 0; i < over; i++ {
		if err := queue.Push(Event{ID: fmt.Sprintf("event-%04d", i), AgentID: "codex", EventType: "completed", Timestamp: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	queue.mu.Lock()
	kept := len(queue.order)
	queue.mu.Unlock()
	// After pushing twice the cap the table holds exactly the cap: far fewer
	// entries mean the eviction limit is a different number than the declared
	// one, and the ledger would be rejected on restore.
	if kept != ledgerIdentityCap {
		t.Fatalf("identities kept = %d, want exactly %d: the eviction limit is not the declared cap",
			kept, ledgerIdentityCap)
	}
	if _, err := readLedger(path); err != nil {
		t.Fatalf("a ledger this writer produced must be readable: %v", err)
	}
}
