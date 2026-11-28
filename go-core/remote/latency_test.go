package remote

import (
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
