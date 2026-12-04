package events

import (
	"path/filepath"
	"testing"
	"time"
)

// TestWriteBoundaryNeverProjectsAnUnrestorableKind covers the half that the
// queue guard does not: a future writer (or an older ledger) holding a kind the
// reader cannot normalize must not produce a record that reads back as corrupt.
// The event is dropped from the ledger but stays visible in memory.
func TestWriteBoundaryNeverProjectsAnUnrestorableKind(t *testing.T) {
	if _, ok := storedEventFrom(Event{ID: "future", AgentID: "codex", EventType: "futureKind"}); ok {
		t.Fatal("an unregistered kind must not be projected into the ledger")
	}
	// A kind-less push is legitimate in memory but must not reach the ledger: the
	// stored event_type is a whitelist, so an empty value would be rejected on read.
	if _, ok := storedEventFrom(Event{ID: "plain", AgentID: "codex"}); ok {
		t.Fatal("an absent kind must not be projected into the ledger")
	}
	if stored, ok := storedEventFrom(Event{ID: "alias", AgentID: "codex", EventType: "cost_spike"}); !ok || stored.EventType != "costSpike" {
		t.Fatalf("a registered alias must normalize: %+v %v", stored, ok)
	}

	// The projection of a queue holding such an event must still be readable.
	path := filepath.Join(t.TempDir(), "ledger.json")
	payload := ledgerPayload{SchemaVersion: ledgerSchema, Identities: []string{"known"}}
	stored, ok := storedEventFrom(Event{ID: "known", AgentID: "codex", EventType: "completed"})
	if !ok {
		t.Fatal("a registered kind must project")
	}
	payload.Pending = append(payload.Pending, stored)
	if err := writeLedger(path, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	reopened := NewQueue()
	defer reopened.ClosePersistence(time.Second)
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatalf("ledger must be readable: %v", err)
	}
}
