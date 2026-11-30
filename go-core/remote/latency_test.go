package remote

import (
	"sync"
	"testing"
	"time"

	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

func TestLatencyKeepsRankAndBound(t *testing.T) {
	var latency Latency
	for _, value := range []int64{5, 1, 9, 3, 7, 2, 8, 4, 6, 10} {
		if !latency.Record(value) {
			t.Fatalf("non-negative sample rejected: %d", value)
		}
	}
	if summary := latency.Summary(); summary.Samples != 10 || summary.P95MS == nil || *summary.P95MS != 10 || summary.MeetsTarget != nil || summary.VerdictAvailable {
		t.Fatalf("ten samples should not judge: %+v", summary)
	}
	for i := 0; i < MaxLatencySamples+20; i++ {
		latency.Record(int64(i))
	}
	if summary := latency.Summary(); summary.Samples != MaxLatencySamples {
		t.Fatalf("sample bound: %+v", summary)
	}
	if latency.Record(-1) {
		t.Fatal("negative sample accepted")
	}
	if summary := latency.Summary(); summary.Discarded != 1 || summary.VerdictAvailable || summary.MeetsTarget != nil {
		t.Fatalf("discarded sample must block verdict: %+v", summary)
	}
}

func TestLatencyVerdictAtTarget(t *testing.T) {
	var latency Latency
	for i := 0; i < MinSamplesForVerdict; i++ {
		latency.Record(TargetP95MS)
	}
	summary := latency.Summary()
	if !summary.VerdictAvailable || summary.MeetsTarget == nil || !*summary.MeetsTarget {
		t.Fatalf("target boundary: %+v", summary)
	}
	for i := 0; i < 5; i++ {
		latency.Record(TargetP95MS + 1)
	}
	if summary := latency.Summary(); summary.MeetsTarget == nil || *summary.MeetsTarget {
		t.Fatalf("above target not judged: %+v", summary)
	}
}

func TestNotifierRecordsOnlyNetworkAttemptLatency(t *testing.T) {
	notifier := newTestNotifier(func(render.Request) outcome { return outcome{accepted: true} }, func(Channel) (string, bool) { return "token", true })
	policy := testPolicy()
	policy.MasterEnabled = false
	notifier.Dispatch(testInputs(), policy, CustomHTTP, testConfig(), Presence{})
	if summary := notifier.LatencySummary(); summary.Samples != 0 {
		t.Fatalf("gated decision recorded latency: %+v", summary)
	}
	notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if summary := notifier.LatencySummary(); summary.Samples != 1 || summary.P95MS == nil {
		t.Fatalf("network decision latency: %+v", summary)
	}
	_ = time.Now
	s := settings.Default()
	_ = s
}

// TestSummaryDescribesOneMoment pins the consistency the earlier implementation
// could not promise: it read the sample count under one lock and the percentile
// under another, so a Record() landing between them produced a summary whose
// verdict came from one sample set and whose p95 came from another.
//
// The invariant checked here is the one an operator acts on: when the summary
// claims a verdict, the percentile it reports must have been computed from at
// least the samples the verdict requires.
//
// Honest limit: this test pins the identity between the fields, not the lock
// count. A two-lock implementation that samples the count and the percentile at
// different moments still satisfies every identity below, because each field is
// individually consistent — the inconsistency is between them, and it needs an
// interleaving that a test cannot produce reliably. The single-lock form in
// latency.go is therefore a structural fix guarded by review, not by this test.
func TestSummaryDescribesOneMoment(t *testing.T) {
	var latency Latency
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for {
			select {
			case <-stop:
				return
			default:
				latency.Record(10)
			}
		}
	}()
	defer func() {
		close(stop)
		writer.Wait()
	}()
	for round := 0; round < 2000; round++ {
		summary := latency.Summary()
		if summary.VerdictAvailable && summary.P95MS == nil {
			t.Fatalf("a verdict without a percentile is not a verdict: %+v", summary)
		}
		if summary.P95MS == nil && summary.Samples > 0 {
			t.Fatalf("samples without a percentile contradicts itself: %+v", summary)
		}
		if summary.VerdictAvailable && summary.Samples < MinSamplesForVerdict {
			t.Fatalf("a verdict needs %d samples: %+v", MinSamplesForVerdict, summary)
		}
	}
}
