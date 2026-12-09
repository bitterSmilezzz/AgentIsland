package managedrun

import (
	"math"
	"testing"
)

func slotRegistry(t *testing.T) *SlotRegistry {
	t.Helper()
	registry := NewSlotRegistry()
	registry.RegisterRuntime("local", 2)
	return registry
}

// A slot that was taken comes back when the holder releases it with the
// version it was given. Without this the pool only leaks.
func TestSlotAcquireThenReleaseReturnsTheSlot(t *testing.T) {
	registry := slotRegistry(t)
	version, err := registry.Acquire("local", "task-a")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if registry.Used("local") != 1 || registry.Idle("local") != 1 {
		t.Fatalf("after one acquire: used=%d idle=%d", registry.Used("local"), registry.Idle("local"))
	}
	if err := registry.Release("local", "task-a", version); err != nil {
		t.Fatalf("release: %v", err)
	}
	if registry.Used("local") != 0 || registry.Idle("local") != 2 {
		t.Fatalf("after release: used=%d idle=%d", registry.Used("local"), registry.Idle("local"))
	}
	if _, held := registry.LeaseVersion("local", "task-a"); held {
		t.Fatal("the lease must be gone after a released version")
	}
}

// A repeated dispatch of the same task must not count twice: the pool would
// look full while two of its slots are the same task's.
func TestSlotRepeatedAcquireIsIdempotent(t *testing.T) {
	registry := slotRegistry(t)
	first, err := registry.Acquire("local", "task-a")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	second, err := registry.Acquire("local", "task-a")
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if second != first {
		t.Fatalf("a repeat must return the version already held: %d vs %d", second, first)
	}
	if registry.Used("local") != 1 {
		t.Fatalf("a repeat must not inflate the count, got %d", registry.Used("local"))
	}
}

// Exhaustion refuses and leaves the books untouched: a refusal that still
// decremented idle would let the next caller through into an overfull pool.
func TestSlotExhaustionRefusesWithoutTouchingTheCount(t *testing.T) {
	registry := slotRegistry(t)
	if _, err := registry.Acquire("local", "task-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Acquire("local", "task-b"); err != nil {
		t.Fatal(err)
	}
	if registry.Used("local") != 2 || registry.Idle("local") != 0 {
		t.Fatalf("the pool should be full: used=%d idle=%d", registry.Used("local"), registry.Idle("local"))
	}
	if _, err := registry.Acquire("local", "task-c"); err != LeaseSlotExhausted {
		t.Fatalf("a third task: got %v, want slot_exhausted", err)
	}
	if registry.Used("local") != 2 {
		t.Fatalf("a refused acquire changed the count: %d", registry.Used("local"))
	}
}

// The reason a lease carries a version at all: a release that arrives late must
// not take the slot from whoever holds it now.
func TestSlotLateReleaseCannotTakeTheNewHolderSlot(t *testing.T) {
	registry := slotRegistry(t)
	firstVersion, err := registry.Acquire("local", "task-a")
	if err != nil {
		t.Fatal(err)
	}
	// Ownership moves within the same task: the count stays, the version moves on.
	secondVersion, err := registry.Transfer("local", "task-a")
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if secondVersion == firstVersion {
		t.Fatal("a transfer must advance the version")
	}
	if registry.Used("local") != 1 {
		t.Fatalf("a transfer must not change the count: %d", registry.Used("local"))
	}
	// The previous holder's version is now stale and must not release anything.
	if err := registry.Release("local", "task-a", firstVersion); err != LeaseStale {
		t.Fatalf("a late release: got %v, want stale_lease", err)
	}
	if registry.Used("local") != 1 {
		t.Fatalf("a stale release changed the count: %d", registry.Used("local"))
	}
	if err := registry.Release("local", "task-a", secondVersion); err != nil {
		t.Fatalf("the current holder can still release: %v", err)
	}
}

// Releasing a task that holds nothing would invent a free slot.
func TestSlotReleasingATaskWithoutALeaseIsRefused(t *testing.T) {
	registry := slotRegistry(t)
	if err := registry.Release("local", "task-a", 1); err != LeaseAbsent {
		t.Fatalf("got %v, want no_lease", err)
	}
	if registry.Used("local") != 0 || registry.Idle("local") != 2 {
		t.Fatalf("a refused release changed the pool: used=%d idle=%d", registry.Used("local"), registry.Idle("local"))
	}
}

// An unknown runtime is refused on every path rather than silently creating a
// pool, which would make a typo look like a working runtime with no limit.
func TestSlotUnknownRuntimeIsRefused(t *testing.T) {
	registry := slotRegistry(t)
	if _, err := registry.Acquire("nowhere", "task-a"); err != LeaseUnknownRuntime {
		t.Fatalf("acquire: got %v", err)
	}
	if err := registry.Release("nowhere", "task-a", 1); err != LeaseUnknownRuntime {
		t.Fatalf("release: got %v", err)
	}
	if _, err := registry.Transfer("nowhere", "task-a"); err != LeaseUnknownRuntime {
		t.Fatalf("transfer: got %v", err)
	}
	if registry.Used("nowhere") != 0 {
		t.Fatalf("an unknown runtime must report no usage, got %d", registry.Used("nowhere"))
	}
}

// Versions are never reused, even after every lease is gone: deriving the next
// version from the surviving leases would restart at 1 and let a very late
// release from version 1 collide with a new holder's version 1.
func TestSlotLeaseVersionsAreNeverReused(t *testing.T) {
	registry := slotRegistry(t)
	seen := map[uint64]bool{}
	for i := 0; i < 4; i++ {
		task := "task-" + string(rune('a'+i))
		version, err := registry.Acquire("local", task)
		if err != nil {
			t.Fatalf("acquire %s: %v", task, err)
		}
		if seen[version] {
			t.Fatalf("version %d was reused", version)
		}
		seen[version] = true
		if err := registry.Release("local", task, version); err != nil {
			t.Fatalf("release %s: %v", task, err)
		}
	}
	// Even with an empty pool the next version keeps climbing.
	version, err := registry.Acquire("local", "task-after")
	if err != nil {
		t.Fatal(err)
	}
	if seen[version] {
		t.Fatalf("a version was reused after the pool drained: %d", version)
	}
}

func TestSlotVersionExhaustionPreservesExistingLease(t *testing.T) {
	registry := slotRegistry(t)
	registry.poolName["local"].versionCounter = math.MaxUint64 - 1
	version, err := registry.Acquire("local", "task-a")
	if err != nil || version != math.MaxUint64 {
		t.Fatalf("last available version: got %d, %v", version, err)
	}
	if got, err := registry.Acquire("local", "task-a"); err != nil || got != version {
		t.Fatalf("repeated acquisition must keep the held version: got %d, %v", got, err)
	}
	if got, err := registry.Acquire("local", "task-b"); err != LeaseVersionExhausted || got != 0 {
		t.Fatalf("new acquisition at the version limit: got %d, %v", got, err)
	}
	if got, err := registry.Transfer("local", "task-a"); err != LeaseVersionExhausted || got != 0 {
		t.Fatalf("transfer at the version limit: got %d, %v", got, err)
	}
	if got, held := registry.LeaseVersion("local", "task-a"); !held || got != version || registry.Used("local") != 1 {
		t.Fatalf("refused operations changed the lease: version=%d held=%t used=%d", got, held, registry.Used("local"))
	}
	if err := registry.Release("local", "task-a", version); err != nil {
		t.Fatalf("the existing lease can still be released: %v", err)
	}
	if got, err := registry.Acquire("local", "task-a"); err != LeaseVersionExhausted || got != 0 {
		t.Fatalf("draining the pool must not recycle versions: got %d, %v", got, err)
	}
}

// Lowering a limit does not evict a held slot: the holder keeps its lease, and
// only new acquisitions are refused until the pool drains.
func TestSlotLoweringTheLimitKeepsHeldLeases(t *testing.T) {
	registry := slotRegistry(t)
	firstVersion, err := registry.Acquire("local", "task-a")
	if err != nil {
		t.Fatal(err)
	}
	registry.SetMaxConcurrency("local", 1)
	if registry.Used("local") != 1 || registry.Idle("local") != 0 {
		t.Fatalf("the held slot stays: used=%d idle=%d", registry.Used("local"), registry.Idle("local"))
	}
	if _, err := registry.Acquire("local", "task-b"); err != LeaseSlotExhausted {
		t.Fatalf("a new acquisition: got %v", err)
	}
	if err := registry.Release("local", "task-a", firstVersion); err != nil {
		t.Fatalf("the existing holder can still release: %v", err)
	}
}
