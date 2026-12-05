package uiassets

import (
	"sort"
	"sync"
	"time"
)

// NotifyIntakeLatency is the measurement NOT-01 asks for: the time from the
// structured hook reaching the local HTTP handler to the event being enqueued.
//
// It is deliberately NOT remote.Latency. That one measures outbound delivery and
// is covered by not02.latencyconsistency; a push notification that reached the
// network quickly says nothing about how long this process took to accept and
// enqueue the event. Reusing it would have reported the wrong path as measured.
//
// The sample window is bounded and the answer is honest about it: fewer than
// minNotifyLatencySamples observations is reported as unknown, never as zero.
// A p95 over three samples is not a p95.
type NotifyIntakeLatency struct {
	mu      sync.Mutex
	samples []time.Duration
	Next    time.Time
}

const (
	// notifyLatencyWindow bounds memory the same way the queue bounds its
	// identity table: this runs for the life of the app.
	notifyLatencyWindow = 1000
	// minNotifyLatencySamples is the smallest set a p95 may be read from.
	// nearest-rank on 20 samples is p95 at rank 19 — thin, but defensible;
	// anything less would be reading a percentile off a handful of events.
	minNotifyLatencySamples = 20
)

// Observe records one accepted-then-enqueued interval. A negative interval means
// the clock went backwards (a wall-clock adjustment during the sample); it is
// dropped rather than counted, because a negative duration would silently pull
// the percentile down. Zero is kept: on a coarse clock it is a real measurement,
// and dropping it would thin the sample set on exactly the platforms with the
// lowest timer resolution.
func (n *NotifyIntakeLatency) Observe(d time.Duration) {
	if n == nil || d < 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.samples = append(n.samples, d)
	if len(n.samples) > notifyLatencyWindow {
		n.samples = n.samples[len(n.samples)-notifyLatencyWindow:]
	}
}

// Report returns the nearest-rank p95 over the current window and how many
// samples it rests on. Known is false below minNotifyLatencySamples, and the
// percentile is then meaningless — callers must show it as unknown.
func (n *NotifyIntakeLatency) Report() (p95 time.Duration, samples int, known bool) {
	if n == nil {
		return 0, 0, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	samples = len(n.samples)
	if samples < minNotifyLatencySamples {
		return 0, samples, false
	}
	ordered := make([]time.Duration, samples)
	copy(ordered, n.samples)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	// nearest-rank: ceil(0.95 * N) — for N=20 that is rank 19.
	rank := (95*samples + 99) / 100
	if rank < 1 {
		rank = 1
	}
	if rank > samples {
		rank = samples
	}
	return ordered[rank-1], samples, true
}

// StartNotifyIntake stamps the instant the request was accepted. It returns the
// closure that records the enqueue side, so the two ends of the interval are
// read from the same monotonic clock pair used by the caller.
func (a *API) StartNotifyIntake() func() {
	start := time.Now()
	return func() {
		if a.NotifyLatency != nil {
			a.NotifyLatency.Observe(time.Since(start))
		}
	}
}
