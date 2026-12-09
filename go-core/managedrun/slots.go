package managedrun

import "math"

// Slot leases answer "is this slot still yours" for a task that occupies one
// concurrency slot of a runtime. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/slot_lease.rs, pure judgement:
// no IO, no process.
//
// The alternative that was rejected is a bare counter. A bare counter does not
// know who holds the slot, so a late release subtracts somebody else's占用 —
// the books stop matching the truth and the runtime oversells. A version on
// every lease is exactly the information a bare counter lacks: a holder must
// present the version it was granted, and a stale version is refused with the
// books untouched instead of quietly decrementing a new holder.

// LeaseRefusal is the fixed refusal code. Each has its own value because the
// caller's next step differs: retry later, stop retrying, or refresh the lease.
type LeaseRefusal string

const (
	LeaseUnknownRuntime   LeaseRefusal = "unknown_runtime"
	LeaseSlotExhausted    LeaseRefusal = "slot_exhausted"
	LeaseStale            LeaseRefusal = "stale_lease"
	LeaseAbsent           LeaseRefusal = "no_lease"
	LeaseVersionExhausted LeaseRefusal = "lease_version_exhausted"
)

func (r LeaseRefusal) Error() string { return string(r) }

// slotPool is one runtime's slot budget and the leases that consume it.
type slotPool struct {
	maxConcurrency int
	used           int
	leases         map[string]uint64
	versionCounter uint64
}

func newSlotPool(maxConcurrency int) *slotPool {
	return &slotPool{maxConcurrency: maxConcurrency, leases: map[string]uint64{}}
}

func (p *slotPool) idle() int {
	if p.used >= p.maxConcurrency {
		return 0
	}
	return p.maxConcurrency - p.used
}

// nextVersion increments the pool's counter. It is deliberately not
// "max(existing)+1": once every lease is gone that would restart at 1, and a
// late release from version 1 would then collide with a new holder's version 1.
func (p *slotPool) nextVersion() (uint64, error) {
	if p.versionCounter == math.MaxUint64 {
		return 0, LeaseVersionExhausted
	}
	p.versionCounter++
	return p.versionCounter, nil
}

// acquire is idempotent per task: a repeated dispatch returns the version it
// already holds instead of counting the slot twice, which would make the pool
// look full when it is not. Exhaustion refuses without touching the count.
func (p *slotPool) acquire(taskID string) (uint64, error) {
	if version, held := p.leases[taskID]; held {
		return version, nil
	}
	if p.used >= p.maxConcurrency {
		return 0, LeaseSlotExhausted
	}
	version, err := p.nextVersion()
	if err != nil {
		return 0, err
	}
	p.leases[taskID] = version
	p.used++
	return version, nil
}

// release requires the version the caller was granted. A mismatched version is
// a late or stale release: it must not remove a lease that has since changed
// hands, and it must not decrement the count at all. A task with no lease is
// refused too — releasing a slot nobody holds would invent a free slot.
func (p *slotPool) release(taskID string, version uint64) error {
	current, held := p.leases[taskID]
	if !held {
		return LeaseAbsent
	}
	if current != version {
		return LeaseStale
	}
	delete(p.leases, taskID)
	if p.used > 0 {
		p.used--
	}
	return nil
}

// transfer moves ownership of the same slot to a new holder: the count stays,
// the version advances so the previous holder's version is immediately stale.
// The archive's table keys leases by task, not by holder, so a transfer is a
// version bump on the task's lease — that is the ported behaviour, not an
// oversight.
func (p *slotPool) transfer(taskID string) (uint64, error) {
	if _, held := p.leases[taskID]; !held {
		return 0, LeaseAbsent
	}
	version, err := p.nextVersion()
	if err != nil {
		return 0, err
	}
	p.leases[taskID] = version
	return version, nil
}

// SlotRegistry maps a runtime to its slot pool.
type SlotRegistry struct {
	poolName map[string]*slotPool
}

func NewSlotRegistry() *SlotRegistry { return &SlotRegistry{poolName: map[string]*slotPool{}} }

// RegisterRuntime records a runtime and its limit. Registering again keeps
// existing leases: lowering the limit does not evict a held slot, it only stops
// new acquisitions until the pool drains.
func (r *SlotRegistry) RegisterRuntime(runtime string, maxConcurrency int) {
	if _, exists := r.poolName[runtime]; !exists {
		r.poolName[runtime] = newSlotPool(maxConcurrency)
	}
}

// SetMaxConcurrency overrides a runtime's limit, creating the pool if needed.
func (r *SlotRegistry) SetMaxConcurrency(runtime string, maxConcurrency int) {
	if pool, exists := r.poolName[runtime]; exists {
		pool.maxConcurrency = maxConcurrency
		return
	}
	r.poolName[runtime] = newSlotPool(maxConcurrency)
}

func (r *SlotRegistry) pool(runtime string) (*slotPool, error) {
	pool, exists := r.poolName[runtime]
	if !exists {
		return nil, LeaseUnknownRuntime
	}
	return pool, nil
}

func (r *SlotRegistry) Acquire(runtime, taskID string) (uint64, error) {
	pool, err := r.pool(runtime)
	if err != nil {
		return 0, err
	}
	return pool.acquire(taskID)
}

func (r *SlotRegistry) Release(runtime, taskID string, version uint64) error {
	pool, err := r.pool(runtime)
	if err != nil {
		return err
	}
	return pool.release(taskID, version)
}

func (r *SlotRegistry) Transfer(runtime, taskID string) (uint64, error) {
	pool, err := r.pool(runtime)
	if err != nil {
		return 0, err
	}
	return pool.transfer(taskID)
}

func (r *SlotRegistry) Used(runtime string) int {
	if pool, exists := r.poolName[runtime]; exists {
		return pool.used
	}
	return 0
}

func (r *SlotRegistry) Idle(runtime string) int {
	if pool, exists := r.poolName[runtime]; exists {
		return pool.idle()
	}
	return 0
}

func (r *SlotRegistry) LeaseVersion(runtime, taskID string) (uint64, bool) {
	pool, exists := r.poolName[runtime]
	if !exists {
		return 0, false
	}
	version, held := pool.leases[taskID]
	return version, held
}
