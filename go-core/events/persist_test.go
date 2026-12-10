package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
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
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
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
	writeLedgerFixture(t, path, original)
	queue := NewQueue()
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.EnablePersistence(path); err == nil || err.Error() != "通知账本损坏" {
		t.Fatalf("expected JSON parsing to reject the fixture, got %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != string(original) {
		t.Fatalf("malformed ledger was changed: %q %v", body, err)
	}
	if status := queue.PersistenceStatus(); !status.Blocked || status.Healthy || status.Error == "" {
		t.Fatalf("blocked status: %+v", status)
	}
}

func TestNotifyLedgerRejectsTrailingData(t *testing.T) {
	valid := []byte(`{"schema_version":1,"identities":[],"pending":[]}`)
	for _, tc := range []struct {
		name   string
		suffix string
		valid  bool
	}{
		{name: "whitespace", suffix: " \n\t", valid: true},
		{name: "second document", suffix: "\n{}"},
		{name: "damaged tail", suffix: "\n{broken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notify-ledger.json")
			original := append(append([]byte(nil), valid...), tc.suffix...)
			writeLedgerFixture(t, path, original)
			queue := NewQueue()
			t.Cleanup(func() { queue.ClosePersistence(time.Second) })
			err := queue.EnablePersistence(path)
			if tc.valid {
				if err != nil {
					t.Fatalf("trailing whitespace: %v", err)
				}
				return
			}
			if err == nil || err.Error() != "通知账本损坏" {
				t.Fatalf("unexpected result for trailing data: %v", err)
			}
			if err := queue.Push(Event{ID: "new", AgentID: "codex", EventType: "completed"}); err != nil {
				t.Fatal(err)
			}
			queue.ClosePersistence(time.Second)
			if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
				t.Fatalf("malformed ledger must retain its original bytes: %q, %v", got, err)
			}
		})
	}
}

func TestNotifyLedgerChecksCombinedIdentityCapacity(t *testing.T) {
	identities := make([]string, ledgerIdentityCap)
	for i := range identities {
		identities[i] = fmt.Sprintf("identity-%d", i)
	}
	for _, tc := range []struct {
		name      string
		pendingID string
		overflow  bool
	}{
		{name: "pending identity already in window", pendingID: identities[len(identities)-1]},
		{name: "pending identity exceeds window", pendingID: "outside-window", overflow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "notify-ledger.json")
			original, err := json.Marshal(ledgerPayload{SchemaVersion: ledgerSchema, Identities: identities,
				Pending: []storedEvent{{ID: tc.pendingID, AgentID: "codex", EventType: "completed"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeLedgerFixture(t, path, original)
			queue := NewQueue()
			t.Cleanup(func() { queue.ClosePersistence(time.Second) })
			err = queue.EnablePersistence(path)
			if !tc.overflow {
				if err != nil || queue.RestoredCount() != 1 {
					t.Fatalf("pending ID already in the window must count once: restored=%d, err=%v", queue.RestoredCount(), err)
				}
				return
			}
			if err == nil {
				queue.Ack()
				if !queue.FlushPersistence(time.Second) {
					t.Fatal("unexpectedly accepted, then failed to save")
				}
				_, restartErr := readLedger(path)
				t.Fatalf("combined identities exceeded capacity but restored; after acknowledgment, the next read returned %v", restartErr)
			}
			if err.Error() != "通知账本身份超过上限" || !queue.PersistenceStatus().Blocked || queue.RestoredCount() != 0 || queue.Head() != nil {
				t.Fatalf("overflow must block before restoration: status=%+v, err=%v", queue.PersistenceStatus(), err)
			}
			if _, err := readLedger(path); err == nil {
				t.Fatal("ledger reader must reject overflow before restoration")
			}
			queue.Ack()
			queue.ClosePersistence(time.Second)
			if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
				t.Fatal("overflow ledger must retain its original bytes")
			}
		})
	}
}

func TestNotifyLedgerRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := writeLedger(target, ledgerPayload{SchemaVersion: ledgerSchema}); err != nil {
		t.Fatal(err)
	}
	if payload, err := readLedger(target); err != nil || payload == nil {
		t.Fatalf("the symlink target must itself be a valid ledger: %v", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		const windowsPrivilegeNotHeld = syscall.Errno(1314)
		if runtime.GOOS == "windows" && errors.Is(err, windowsPrivilegeNotHeld) {
			t.Skip("Windows account lacks permission to create symbolic links")
		}
		t.Fatal(err)
	}
	queue := NewQueue()
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.EnablePersistence(link); !errors.Is(err, errUnsafeLedgerFile) {
		t.Fatalf("expected the link to be rejected as unsafe, got %v", err)
	}
}

func TestNotifyLedgerRejectsUnknownAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	payload := ledgerPayload{SchemaVersion: ledgerSchema, Pending: []storedEvent{{ID: "one", AgentID: "not-a-profile", EventType: "attention"}}}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	writeLedgerFixture(t, path, body)
	queue := NewQueue()
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.EnablePersistence(path); err == nil || err.Error() != "通知账本事件字段无效" {
		t.Fatalf("expected event validation to reject the unknown agent, got %v", err)
	}
}

func writeLedgerFixture(t *testing.T, path string, body []byte) {
	t.Helper()
	file, err := createLedgerTemp(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		t.Fatal(err)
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

// TestNotifyLedgerRefusesAFileOverTheSizeLimit pins the bound that keeps a
// bloated ledger from being decoded at all. Removing `info.Size() >
// ledgerMaxBytes` left every case here green — the malformed-file case stops
// earlier, at JSON parsing, so nothing exercised the size rule. The distinction
// matters: a file over the limit is not "corrupt", it is too big to trust, and
// the original bytes must stay untouched either way.
func TestNotifyLedgerRefusesAFileOverTheSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	// Just over the limit, and valid JSON, so the only thing that can reject it
	// is the size rule itself.
	padding := strings.Repeat("x", ledgerMaxBytes)
	original := []byte(`{"schema_version":1,"identities":[],"pending":[],"padding":"` + padding + `"}`)
	writeLedgerFixture(t, path, original)
	queue := NewQueue()
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.EnablePersistence(path); err == nil || err.Error() != "通知账本超过大小上限" {
		t.Fatalf("a ledger over the size limit must be refused, got %v", err)
	}
	// The bytes stay as they were: refusing to read is not licence to rewrite.
	body, err := os.ReadFile(path)
	if err != nil || len(body) != len(original) {
		t.Fatalf("the oversized ledger was changed: %d bytes, %v", len(body), err)
	}
	if status := queue.PersistenceStatus(); !status.Blocked || status.Healthy || status.Error == "" {
		t.Fatalf("blocked status: %+v", status)
	}
}
