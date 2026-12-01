package gateway

import "testing"

// TestSpendUsageKeepsRealUpstreamUsage pins the ordinary path: a record that
// reached an upstream contributes its usage.
func TestSpendUsageKeepsRealUpstreamUsage(t *testing.T) {
	usage := map[string]int64{"input": 100, "output": 20}
	got := SpendUsage("up", usage)
	if got["input"] != 100 || got["output"] != 20 {
		t.Fatalf("real usage must stay spendable: %+v", got)
	}
}

// TestSpendUsageExcludesCacheAvoidedUsage is the rule the ledger's "no double
// counting" line depends on: a cache hit's usage is the usage it avoided, and
// must never become spend.
func TestSpendUsageExcludesCacheAvoidedUsage(t *testing.T) {
	if got := SpendUsage(CacheUpstreamSentinel, map[string]int64{"input": 100}); got != nil {
		t.Fatalf("a cache hit spent nothing: %+v", got)
	}
	if !IsCacheHit(CacheUpstreamSentinel) {
		t.Fatal("the sentinel must be recognised as a hit")
	}
	if IsCacheHit("up") {
		t.Fatal("a real upstream must not read as a cache hit")
	}
}

// TestSpendUsageKeepsUnrecordedAsUnknown keeps the third case apart: no usage at
// all is unknown, not zero, and an empty measured usage is not the same thing.
func TestSpendUsageKeepsUnrecordedAsUnknown(t *testing.T) {
	if got := SpendUsage("up", nil); got != nil {
		t.Fatalf("an unrecorded figure is not spendable: %+v", got)
	}
	if got := SpendUsage("up", map[string]int64{}); got == nil {
		t.Fatal("an empty measured usage is a zero, not an absence")
	}
}
