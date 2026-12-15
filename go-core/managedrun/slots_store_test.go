package managedrun

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSlotStoreRoundTripsLeasesAndCounter(t *testing.T) {
	dir := t.TempDir()
	reg := NewSlotRegistry()
	reg.RegisterRuntime("local", 2)
	first, err := reg.Acquire("local", "task-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(dir); err != nil {
		t.Fatal(err)
	}
	back, err := LoadSlotRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.Used("local") != 1 || back.Idle("local") != 1 {
		t.Fatalf("used=%d idle=%d", back.Used("local"), back.Idle("local"))
	}
	if v, ok := back.LeaseVersion("local", "task-a"); !ok || v != first {
		t.Fatalf("version %d %v", v, ok)
	}
	// A late release from before the restart is still accepted with its version.
	if err := back.Release("local", "task-a", first); err != nil {
		t.Fatal(err)
	}
	// And the counter did not restart: a new lease gets a higher version.
	next, err := back.Acquire("local", "task-b")
	if err != nil {
		t.Fatal(err)
	}
	if next <= first {
		t.Fatalf("version reused across restart: %d <= %d", next, first)
	}
}

func TestSlotStoreKeepsHeldLeasesWhenLimitIsLowered(t *testing.T) {
	dir := t.TempDir()
	reg := NewSlotRegistry()
	reg.RegisterRuntime("local", 2)
	first, _ := reg.Acquire("local", "task-a")
	second, _ := reg.Acquire("local", "task-b")
	reg.SetMaxConcurrency("local", 1)
	if err := reg.Save(dir); err != nil {
		t.Fatal(err)
	}
	back, err := LoadSlotRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.Used("local") != 2 || back.Idle("local") != 0 {
		t.Fatalf("lowering the limit must keep held leases: used=%d idle=%d", back.Used("local"), back.Idle("local"))
	}
	if v, ok := back.LeaseVersion("local", "task-b"); !ok || v != second {
		t.Fatalf("held version %d %v", v, ok)
	}
	if _, err := back.Acquire("local", "task-c"); err != LeaseSlotExhausted {
		t.Fatalf("got %v", err)
	}
	if err := back.Release("local", "task-a", first); err != nil {
		t.Fatal(err)
	}
	// A late release with the stale version must still be refused after restart.
	if _, err := back.Transfer("local", "task-b"); err != nil {
		t.Fatal(err)
	}
	if err := back.Release("local", "task-b", second); err != LeaseStale {
		t.Fatalf("got %v", err)
	}
}

func TestSlotStoreMissingFileIsEmptyRegistry(t *testing.T) {
	reg, err := LoadSlotRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if reg.Used("local") != 0 {
		t.Fatal("fresh registry must be empty")
	}
	if _, err := reg.Acquire("local", "task-a"); err != LeaseUnknownRuntime {
		t.Fatalf("got %v", err)
	}
}

func TestSlotStoreCorruptFileIsRefusedNotEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, slotStoreFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSlotRegistry(dir); err != SlotStoreCorruptErr {
		t.Fatalf("got %v", err)
	}
}

func TestSlotStoreRefusesInconsistentUsedCount(t *testing.T) {
	dir := t.TempDir()
	body := []byte(`{"pools":{"local":{"max_concurrency":2,"used":5,"version_counter":3,"leases":{"task-a":1}}}}`)
	if err := os.WriteFile(filepath.Join(dir, slotStoreFile), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSlotRegistry(dir); err != SlotStoreCorruptErr {
		t.Fatalf("got %v", err)
	}
}

func TestSlotStoreRefusesVersionAboveCounter(t *testing.T) {
	dir := t.TempDir()
	body := []byte(`{"pools":{"local":{"max_concurrency":2,"used":1,"version_counter":1,"leases":{"task-a":2}}}}`)
	if err := os.WriteFile(filepath.Join(dir, slotStoreFile), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSlotRegistry(dir); err != SlotStoreCorruptErr {
		t.Fatalf("got %v", err)
	}
}

func TestSlotStoreRefusesOversizeFile(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, maxSlotBytes+1)
	if err := os.WriteFile(filepath.Join(dir, slotStoreFile), big, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSlotRegistry(dir); err != SlotStoreReadableErr {
		t.Fatalf("got %v", err)
	}
}
