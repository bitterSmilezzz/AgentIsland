package events

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"
)

// soakBudget reads the fixed load budget for the L7 soak. The test always runs a
// short version so the ci gate stays bounded; a longer run is opt-in via
// AGENTISLAND_QUEUE_SOAK_SECONDS (and AGENTISLAND_QUEUE_SOAK_RATE for the target
// enqueue rate), which is how a real long run is produced.
func soakBudget(t *testing.T) (time.Duration, int) {
	t.Helper()
	seconds, rate := 2, 200
	if raw := os.Getenv("AGENTISLAND_QUEUE_SOAK_SECONDS"); raw != "" {
		value, err := strconv.Atoi(raw)
		// 90s is the hard ceiling the registered check can carry: it runs with
		// -timeout 120s, and the soak still needs room for FlushPersistence and the
		// reopen that proves recovery. A larger value would be killed by the test
		// timeout long before it finished, so claiming it were reachable would be a lie.
		if err != nil || value <= 0 || value > 90 {
			t.Fatalf("AGENTISLAND_QUEUE_SOAK_SECONDS must be 1..90 (the registered check runs with -timeout 120s), got %q", raw)
		}
		seconds = value
	}
	if raw := os.Getenv("AGENTISLAND_QUEUE_SOAK_RATE"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 || value > 100000 {
			t.Fatalf("AGENTISLAND_QUEUE_SOAK_RATE must be 1..100000, got %q", raw)
		}
		rate = value
	}
	return time.Duration(seconds) * time.Second, rate
}

// TestQueueSoakAtAFixedRate is the L7 soak: a fixed load (rate x duration) drives
// the queue through the real push/ack path while persistence is enabled, then the
// ledger is reopened to prove the run left a recoverable state. It reports the
// observed budget rather than asserting a wall-clock threshold — a latency
// threshold on a shared machine is not a判据, but "the bounds held, evictions were
// counted, the ledger recovered" is.
func TestQueueSoakAtAFixedRate(t *testing.T) {
	duration, rate := soakBudget(t)
	path := filepath.Join(t.TempDir(), "soak.json")
	queue := NewQueue()
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}

	interval := time.Second / time.Duration(rate)
	if interval <= 0 {
		interval = time.Microsecond
	}
	started := time.Now()
	enqueued, peakPending := 0, 0
	latency := &enqueueLatency{}
	deadline := started.Add(duration)
	for time.Now().Before(deadline) {
		id := fmt.Sprintf("soak-%06d", enqueued)
		pushStarted := time.Now()
		if err := queue.Push(Event{ID: id, AgentID: "codex", EventType: "completed", Timestamp: int64(enqueued)}); err != nil {
			t.Fatalf("push %d: %v", enqueued, err)
		}
		// The requirement ends the measurement when the event sits in the queue, so
		// only the push is timed: the pacing sleep must not inflate the distribution.
		latency.record(time.Since(pushStarted))
		enqueued++
		if count := queue.PendingCount(); count > peakPending {
			peakPending = count
		}
		if peakPending > pendingCap {
			t.Fatalf("pending exceeded its window during the soak: %d > %d", peakPending, pendingCap)
		}
		if enqueued%7 == 0 {
			queue.Ack()
		}
		time.Sleep(interval)
	}
	if enqueued == 0 {
		t.Fatal("soak enqueued nothing")
	}
	if !queue.FlushPersistence(10 * time.Second) {
		t.Fatalf("ledger was not flushed after the soak: %+v", queue.PersistenceStatus())
	}
	stats := queue.Stats()
	if stats.Conflicts != 0 || stats.Duplicates != 0 {
		t.Fatalf("distinct identities must not be conflated during a soak: %+v", stats)
	}
	if stats.Evicted == 0 {
		t.Fatalf("a soak this long must exercise eviction: %+v", stats)
	}
	status := queue.PersistenceStatus()
	if status.Blocked || !status.Healthy || status.Error != "" {
		t.Fatalf("persistence degraded during the soak: %+v", status)
	}
	queue.ClosePersistence(5 * time.Second)

	// Recovery is part of the L7 contract: the ledger written under load must reopen.
	reopened := NewQueue()
	defer reopened.ClosePersistence(5 * time.Second)
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatalf("the soak ledger must reopen: %v", err)
	}
	if restored := reopened.RestoredCount(); restored == 0 || restored > pendingCap {
		t.Fatalf("restored %d events after the soak, want 1..%d", restored, pendingCap)
	}
	payload, err := readLedger(path)
	if payload == nil {
		t.Fatalf("soak ledger unreadable: %v", err)
	}
	if len(payload.Identities) > ledgerIdentityCap {
		t.Fatalf("identity window exceeded on disk: %d > %d", len(payload.Identities), ledgerIdentityCap)
	}
	actual := float64(enqueued) / time.Since(started).Seconds()
	// Bound the total, not the achieved rate. Sleeping between pushes is inherently
	// lossy — a scheduler tick or a parallel Windows runner easily costs 15% of the
	// nominal target, and a rate threshold would then fail a soak whose load was in
	// fact enough. What actually has to be true is that the run pushed more events
	// than either window, which the eviction and identity assertions below already
	// prove; this floor only catches a run that barely pushed anything.
	minimum := duration.Seconds() * float64(rate) * 0.25
	if minimum < 50 {
		minimum = 50
	}
	if float64(enqueued) < minimum {
		t.Fatalf("soak enqueued %d events, below the %d needed to exercise the windows at %d/s", enqueued, int(minimum), rate)
	}
	p95, ok := latency.p95()
	if !ok {
		t.Fatalf("no enqueue latency samples were recorded")
	}
	if latency.dropped != 0 {
		t.Fatalf("negative latency samples make the distribution unknown: %d", latency.dropped)
	}
	if p95 > 1000 {
		t.Fatalf("enqueue p95 is %.3fms, above the 1000ms target", p95)
	}
	t.Logf("soak: %d enqueued in %s (%.1f/s, target %d/s), peak pending %d, evicted %d, restored %d, identities %d, enqueue %s",
		enqueued, time.Since(started).Round(time.Millisecond), actual, rate, peakPending, stats.Evicted, reopened.RestoredCount(), len(payload.Identities), latency.summary())
}

// enqueueLatency records the wall time of a push/ack round trip inside the soak.
// The requirement measures enqueue latency up to the moment the event sits in the
// notification queue; go-core/events had no such measurement, and remote.Latency
// covers outbound delivery, so it cannot stand in for this one.
type enqueueLatency struct {
	samples []float64
	dropped int
}

const maxEnqueueSamples = 1000

func (l *enqueueLatency) record(elapsed time.Duration) {
	ms := float64(elapsed.Microseconds()) / 1000
	if ms < 0 {
		l.dropped++
		return
	}
	if len(l.samples) == maxEnqueueSamples {
		l.samples = l.samples[1:]
	}
	l.samples = append(l.samples, ms)
}

// p95 is nearest-rank: the smallest sample that at least 95% of samples do not
// exceed, which keeps the result an actual observation rather than an inter
// polation between two measurements.
func (l *enqueueLatency) p95() (float64, bool) {
	if len(l.samples) == 0 {
		return 0, false
	}
	values := append([]float64(nil), l.samples...)
	sort.Float64s(values)
	index := (95*len(values) + 99) / 100
	if index < 1 {
		index = 1
	}
	if index > len(values) {
		index = len(values)
	}
	return values[index-1], true
}

func (l *enqueueLatency) summary() string {
	p95, ok := l.p95()
	if !ok {
		return fmt.Sprintf("no samples (dropped %d)", l.dropped)
	}
	return fmt.Sprintf("%d samples p95=%.3fms dropped=%d", len(l.samples), p95, l.dropped)
}
