package events

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNotifyLedgerRestoresWithoutPrivateBodies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(time.Second)
	message, detail := "private body", "private detail"
	for _, event := range []Event{
		{ID: "one", AgentID: "codex", AgentName: "Codex", EventType: "attention", Timestamp: 10, Message: &message, Detail: &detail},
		{ID: "two", AgentID: "claude", EventType: "completed", Timestamp: 20, Duration: 4},
	} {
		if err := queue.Push(event); err != nil {
			t.Fatal(err)
		}
	}
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	status := queue.PersistenceStatus()
	if !status.Enabled || !status.Healthy || !status.Saved || status.Pending || status.SavedGeneration < 2 || status.Failures != 0 {
		t.Fatalf("persistence status: %+v", status)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("ledger permissions: %v %v", info, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "private body") || strings.Contains(string(body), "private detail") || strings.Contains(string(body), "Codex") {
		t.Fatalf("ledger persisted private bodies: %s", body)
	}

	restored := NewQueue()
	if err := restored.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer restored.ClosePersistence(time.Second)
	head, pending, _ := restored.Snapshot()
	if head == nil || head.ID != "one" || pending != 1 || head.EventType != "attention" || head.Message == nil || !strings.Contains(*head.Message, "原始正文未保存") {
		t.Fatalf("restored head: %+v pending=%d", head, pending)
	}
	if err := restored.Push(Event{ID: "one", AgentID: "codex", EventType: "attention"}); err != nil {
		t.Fatal(err)
	}
	if _, pending, _ = restored.Snapshot(); pending != 1 {
		t.Fatalf("duplicate after restore changed queue: %d", pending)
	}
	if stats := restored.Stats(); stats.Duplicates != 1 || stats.Conflicts != 0 {
		t.Fatalf("restored replay counters: %+v", stats)
	}
	restored.Ack()
	if !restored.FlushPersistence(2 * time.Second) {
		t.Fatalf("acknowledgement was not flushed: %+v", restored.PersistenceStatus())
	}
	reopened := NewQueue()
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer reopened.ClosePersistence(time.Second)
	head, pending, _ = reopened.Snapshot()
	if head == nil || head.ID != "two" || pending != 0 {
		t.Fatalf("acknowledgement was not persisted: %+v pending=%d", head, pending)
	}
}

func TestNotifyLedgerPreservesMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	original := []byte("{not-json")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err == nil {
		t.Fatal("malformed ledger was accepted")
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != string(original) {
		t.Fatalf("malformed ledger was changed: %q %v", body, err)
	}
	if status := queue.PersistenceStatus(); !status.Blocked || status.Healthy || status.Error == "" {
		t.Fatalf("blocked status: %+v", status)
	}
}

func TestNotifyLedgerRejectsSymlinkAndUnknownAgent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := NewQueue().EnablePersistence(link); err == nil {
		t.Fatal("symlink ledger was accepted")
	}

	path := filepath.Join(dir, "notify-ledger.json")
	payload := ledgerPayload{SchemaVersion: ledgerSchema, Pending: []storedEvent{{ID: "one", AgentID: "not-a-profile", EventType: "attention"}}}
	body, _ := json.Marshal(payload)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewQueue().EnablePersistence(path); err == nil {
		t.Fatal("unknown agent was accepted")
	}
}

func TestNotifyLedgerHandlesConcurrentEnqueues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer queue.ClosePersistence(2 * time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if err := queue.Push(Event{ID: fmt.Sprintf("event-%02d", id), AgentID: "codex", EventType: "completed", Timestamp: int64(id)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if !queue.FlushPersistence(2 * time.Second) {
		t.Fatalf("concurrent ledger was not flushed: %+v", queue.PersistenceStatus())
	}
	restored := NewQueue()
	if err := restored.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer restored.ClosePersistence(2 * time.Second)
	head, pending, _ := restored.Snapshot()
	if head == nil || pending != 31 || restored.RestoredCount() != 32 {
		t.Fatalf("concurrent restore: head=%+v pending=%d restored=%d", head, pending, restored.RestoredCount())
	}
}
