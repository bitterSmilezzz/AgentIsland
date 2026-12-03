package events

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLedgerPublishFailureLeavesNoResidue pins what a failed publish leaves
// behind on disk.
//
// The property: the ledger is published by renaming a fully written, synced
// temp file over the target. When the publish step fails, the staged temp file
// must be removed — a transient failure otherwise litters the state directory
// with full copies of the ledger, and each retry adds another.
//
// The failure is staged at the publish step, not earlier: the temp file is
// written and synced normally, then the rename cannot land because the target
// name is held by a non-empty directory. A read-only parent would fail while
// creating the temp file and never reach the step whose cleanup is under test —
// the first version of this test did exactly that, and removing the cleanup
// left it green.
//
// What is deliberately not asserted: that the previous ledger file survives.
// The implementation performs no operation on the target before the rename, so
// there is no code path that could destroy it, and an assertion about it would
// pass for every mutation of the publish step. Saying nothing is honest; a
// green assertion that cannot fail is not.
func TestLedgerPublishFailureLeavesNoResidue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Event{ID: "event-01", AgentID: "codex", EventType: "completed", Timestamp: 1}); err != nil {
		t.Fatal(err)
	}
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("initial ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	queue.ClosePersistence(2 * time.Second)

	if _, err := os.ReadFile(path); err != nil {
		t.Fatalf("the first write must produce a readable ledger: %v", err)
	}

	// Hold the target name with a non-empty directory so the rename fails after
	// the temp file has already been written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "occupied"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := writeLedger(path, ledgerPayload{SchemaVersion: ledgerSchema}); err == nil {
		t.Fatal("renaming a file over a non-empty directory must fail")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var residue []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".notify-ledger-") {
			residue = append(residue, entry.Name())
		}
	}
	if len(residue) != 0 {
		t.Fatalf("a failed publish left temp files behind: %v", residue)
	}
}
