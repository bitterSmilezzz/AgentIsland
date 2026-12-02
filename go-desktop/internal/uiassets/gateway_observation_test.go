package uiassets

import (
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// TestGatewayObservationReportsNotMeasured keeps an empty journal from reading
// as a clean service: no samples means the rate is unknown, so it must stay nil
// rather than become 0%. The page renders nil as an em dash for the same reason.
func TestGatewayObservationReportsNotMeasured(t *testing.T) {
	view := ReadGatewayObservation("", 0)
	if view.Configured {
		t.Fatalf("an unset directory is not configured: %+v", view)
	}
	if view.Measured {
		t.Fatalf("nothing was measured: %+v", view)
	}
	if view.ErrorRate != nil || view.CompletionRate != nil {
		t.Fatalf("no samples must leave the rates absent, not zero: %+v", view)
	}
}

// TestGatewayObservationDistinguishesZeroFromUnmeasured is the pair that makes
// the first test meaningful: when a sample exists the rate is reported, so
// "absent" above is not just "we never fill it in".
func TestGatewayObservationDistinguishesZeroFromUnmeasured(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(dir + "/ledger")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteIntent(ledger.Intent{ID: "r1", AtMS: 1000, Model: "m", Upstream: "up", Token: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: "r1", Status: ledger.StatusOK, DurationMS: 12}); err != nil {
		t.Fatal(err)
	}
	view := ReadGatewayObservation(dir, 0)
	if !view.Measured {
		t.Fatalf("one recorded request is a sample: %+v", view)
	}
	if view.ErrorRate == nil || *view.ErrorRate != 0 {
		t.Fatalf("a sample with no failures is a measured zero: %+v", view)
	}
	if view.Requests != 1 || view.OK != 1 {
		t.Fatalf("the counts come from the journal: %+v", view)
	}
	if len(view.Percentiles) == 0 {
		t.Fatalf("a timed request must produce percentiles: %+v", view)
	}
}

// TestGatewayObservationCountsCacheHitsAsServedWithoutLatency pins the rule the
// CLI already applies: a cache hit was served, but its recorded 0 means "no
// upstream call happened", so feeding it to the percentiles would report an
// instant answer for a slow service.
func TestGatewayObservationCountsCacheHitsAsServedWithoutLatency(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(dir + "/ledger")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteIntent(ledger.Intent{ID: "hit", AtMS: 1000, Model: "m", Upstream: gateway.CacheUpstreamSentinel, Token: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: "hit", Status: ledger.StatusOK, DurationMS: 0}); err != nil {
		t.Fatal(err)
	}
	view := ReadGatewayObservation(dir, 0)
	if view.Requests != 1 {
		t.Fatalf("a cache hit is a served request: %+v", view)
	}
	// Measured is about rates, and a served request is a denominator: the error
	// rate is a measured 0 because nothing failed. What a cache hit must not do is
	// contribute a latency sample -- its recorded 0 means "no upstream call", and
	// averaging it in would report an instant answer for a slow service.
	if !view.Measured || view.ErrorRate == nil {
		t.Fatalf("a served request is a measured rate: %+v", view)
	}
	if len(view.Percentiles) != 0 {
		t.Fatalf("a cache hit must contribute no latency sample: %+v", view.Percentiles)
	}
}

// TestGatewayObservationEmptyJournalHasNoRate covers the branch the first test
// cannot reach: a real, readable ledger directory with no records in it. There
// the arithmetic runs and finds nothing, which must leave the rates absent --
// filling them with 0 would turn "no traffic" into "no errors".
func TestGatewayObservationEmptyJournalHasNoRate(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(dir + "/ledger")
	if err != nil {
		t.Fatal(err)
	}
	_ = journal
	view := ReadGatewayObservation(dir, 0)
	if view.Reason != "" {
		t.Fatalf("an existing empty journal is readable: %+v", view)
	}
	if !view.Configured || view.Requests != 0 {
		t.Fatalf("a configured empty journal reports zero requests: %+v", view)
	}
	if view.Measured {
		t.Fatalf("an empty journal measured nothing: %+v", view)
	}
	if view.ErrorRate != nil || view.CompletionRate != nil {
		t.Fatalf("an empty journal must not report a rate: %+v", view)
	}
}
