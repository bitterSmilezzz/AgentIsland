package schedule

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var parityStore = flag.String("schedule-parity-store", "", "write the synthetic v1 store for Rust verification")

var hourly = json.RawMessage(`{"kind":"hourly","minute":0}`)

func testStore(t *testing.T) Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "schedule.json"))
	requireOK(t, err)
	return s
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readStore(t *testing.T, s Store) storedSchedule {
	t.Helper()
	doc, err := load(s.path)
	requireOK(t, err)
	return doc
}

func storeBytes(t *testing.T, s Store) []byte {
	t.Helper()
	bytes, err := os.ReadFile(s.path)
	requireOK(t, err)
	return bytes
}

func TestConcurrentEdits(t *testing.T) {
	s := testStore(t)
	var group sync.WaitGroup
	for i := range 16 {
		group.Go(func() {
			if err := s.Add(fmt.Sprintf("job-%d", i), hourly, "", 100); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	doc := readStore(t, s)
	for i := range 16 {
		if doc.task(fmt.Sprintf("job-%d", i)) == nil {
			t.Fatalf("lost job-%d during concurrent edits", i)
		}
	}
	before := storeBytes(t, s)
	if err := s.Add("job-0", hourly, "", 101); err == nil {
		t.Fatal("duplicate ID accepted")
	}
	requireOK(t, s.Remove("unknown", 102))
	if !bytes.Equal(before, storeBytes(t, s)) {
		t.Fatal("duplicate add or idempotent remove modified the store")
	}
}

func TestRefusedWritesPreserveStore(t *testing.T) {
	for name, original := range map[string]string{
		"malformed": "{", "future": `{"schema":2,"tasks":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			requireOK(t, os.WriteFile(s.path, []byte(original), 0o600))
			if err := s.Add("job", hourly, "skip", 0); err == nil {
				t.Fatal("invalid store accepted for editing")
			}
			if string(storeBytes(t, s)) != original {
				t.Fatal("invalid store was modified")
			}
			// An unsuccessful runner open must release its lifetime lock.
			if _, _, err := s.OpenRunner(0); err == nil {
				t.Fatal("runner opened an invalid store")
			}
			requireOK(t, os.Remove(s.path))
			r, _, err := s.OpenRunner(0)
			requireOK(t, err)
			requireOK(t, r.Close())
		})
	}
	s := testStore(t)
	if err := s.Add("late", json.RawMessage(`{"kind":"once","target_ms":10}`), "", 10); err == nil {
		t.Fatal("past once accepted")
	}
	entries, err := os.ReadDir(filepath.Dir(s.path))
	requireOK(t, err)
	if len(entries) != 0 {
		t.Fatal("invalid request touched the filesystem")
	}
}

func TestStoreAndLockRejectSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a Windows symlink requires developer mode or extra privileges")
	}
	protected := filepath.Join(t.TempDir(), "protected.json")
	original := []byte(`{"schema":1,"tasks":[]}`)
	requireOK(t, os.WriteFile(protected, original, 0o600))
	for _, suffix := range []string{"", ".lock", ".runner.lock"} {
		s := testStore(t)
		path := s.path + suffix
		requireOK(t, os.Symlink(protected, path))
		var err error
		if path == s.path+".runner.lock" {
			var runner *Runner
			runner, _, err = s.OpenRunner(0)
			if runner != nil {
				runner.Close()
			}
		} else {
			err = s.Add("job", hourly, "skip", 0)
		}
		if err == nil {
			t.Fatalf("accepted symlink %s", filepath.Base(path))
		}
		target, err := os.Readlink(path)
		requireOK(t, err)
		if target != protected {
			t.Fatal("symlink target changed")
		}
		requireOK(t, os.Remove(path))
	}
	current, err := os.ReadFile(protected)
	requireOK(t, err)
	if !bytes.Equal(original, current) {
		t.Fatal("linked file was modified")
	}
}

func TestRustReadableWrite(t *testing.T) {
	s := testStore(t)
	if *parityStore != "" {
		var err error
		s, err = OpenStore(*parityStore)
		requireOK(t, err)
	}
	// The fixture intentionally omits the cursor and retry field and uses
	// legacy Unicode IDs plus a noncanonical UUID accepted by the Rust reader.
	original := []byte(`{"schema":1,"tasks":[{"id":"旧任务<&>","spec":{"kind":"daily","hour":9,"minute":30},"overlap":"queue","is_running":true,"run_id":"12345678123412341234123456789ABC","queued_overlaps":2,"fire_count":7,"missed_count":1,"budget_spent":10,"budget_limit":10}]}`)
	requireOK(t, os.WriteFile(s.path, original, 0o600))
	requireOK(t, s.Add("next", json.RawMessage(`{"kind":"once","target_ms":120000}`), "", 0))
	requireOK(t, s.SetPaused("next", true, 1))
	doc := readStore(t, s)
	old := doc.task("旧任务<&>")
	if doc.lastTick == nil || *doc.lastTick != 0 || old == nil || old.queued != 2 || old.retries != 1 ||
		old.runID == nil || old.runID.String() != "12345678-1234-1234-1234-123456789abc" ||
		!old.isRunning || old.missedCount != 1 || old.fireCount != 7 || !old.budgetExhausted() {
		t.Fatalf("legacy state was lost by unrelated edits: %+v", old)
	}
}

func TestInvalidPublicationLeavesOriginal(t *testing.T) {
	s := testStore(t)
	requireOK(t, s.Add("job", hourly, "skip", 0))
	original := storeBytes(t, s)
	doc := readStore(t, s)
	doc.task("job").queued = maxQueuedOverlaps + 1
	if err := doc.save(s.path); err == nil {
		t.Fatal("invalid serialization was published")
	}
	if !bytes.Equal(original, storeBytes(t, s)) {
		t.Fatal("rejected publication changed the original")
	}
}
