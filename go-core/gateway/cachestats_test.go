package gateway

import "testing"

// TestCacheSavingsAddSeparatesHitsMissesAndUnrecorded pins the three-way split
// that makes a savings figure honest: a hit whose stored usage was recorded
// contributes to the total, a hit without one is counted apart, and neither is
// a miss.
func TestCacheSavingsAddSeparatesHitsMissesAndUnrecorded(t *testing.T) {
	var s CacheSavings
	s.Add(CacheUpstreamSentinel, "ok", map[string]int64{"input": 100, "output": 20})
	s.Add("up-1", "ok", map[string]int64{"input": 300})
	s.Add(CacheUpstreamSentinel, "ok", nil)
	s.Add("up-1", "failed", nil)
	// A rejected request never reached an upstream and is not a cache miss.
	s.Add("up-1", "rejected", nil)
	// An interrupted one produced no answer at all: counting it as a miss would
	// make the rate depend on how many requests were cut short.
	s.Add("up-1", "interrupted", nil)

	if s.Hits != 2 {
		t.Fatalf("hits: %+v", s)
	}
	// One upstream call that succeeded and one that failed: both reached an
	// upstream and missed the cache. Rejected and interrupted reached neither.
	if s.Misses != 2 {
		t.Fatalf("only ok and failed count as upstream calls: %+v", s)
	}
	if s.Unrecorded != 1 {
		t.Fatalf("an unmeasured saving must be counted apart: %+v", s)
	}
	if s.Usage["input"] != 100 || s.Usage["output"] != 20 {
		t.Fatalf("the avoided usage must come from the recorded hit only: %+v", s.Usage)
	}
	if rate, ok := s.HitRate(); !ok || rate != 0.5 {
		t.Fatalf("hit rate over four eligible requests: %v %v", rate, ok)
	}
}

// TestCacheSavingsRateIsNotMeasuredWithNoRecords pins "not measured" instead of
// a 0% rate: an empty journal is an absence of data, not a miss for every
// request that never happened.
func TestCacheSavingsRateIsNotMeasuredWithNoRecords(t *testing.T) {
	var s CacheSavings
	if rate, ok := s.HitRate(); ok || rate != 0 {
		t.Fatalf("no records must not read as a rate: %v %v", rate, ok)
	}
	if len(s.Usage) != 0 {
		t.Fatalf("nothing avoided must stay absent: %+v", s.Usage)
	}
}

// TestCacheSavingsDoesNotAliasTheJournalMap keeps a tally from rewriting the
// usage map it read: the journal entry is shared with other readers.
func TestCacheSavingsDoesNotAliasTheJournalMap(t *testing.T) {
	usage := map[string]int64{"input": 10}
	var s CacheSavings
	s.Add(CacheUpstreamSentinel, "ok", usage)
	if len(s.Usage) == 0 {
		t.Fatal("the hit's usage must be tallied")
	}
	// The sum is a fresh map: mutating the caller's map afterwards must not
	// change what was recorded, and mutating the total must not change the
	// caller's map.
	usage["input"] = 999
	if s.Usage["input"] != 10 {
		t.Fatalf("the tally aliased the caller's map: %+v", s.Usage)
	}
	s.Usage["input"] = 777
	if usage["input"] != 999 {
		t.Fatalf("the tally wrote through to the caller's map: %+v", usage)
	}
}
