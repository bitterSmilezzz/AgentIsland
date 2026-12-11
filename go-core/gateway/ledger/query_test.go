package ledger

import "testing"

// GW-14: the request log query. Each case is a way a filter can answer the wrong
// question, and the ones that must NOT match matter as much as the ones that
// must: a query that returns extra rows reads as data that is not there.

func queryFixture() []Entry {
	return []Entry{
		{ID: "a", AtMS: 1000, Model: "m1", Upstream: "u1", Status: StatusOK, DurationMS: 40},
		{ID: "b", AtMS: 2000, Model: "m2", Requested: "alias", Upstream: "u1", Status: StatusOK, DurationMS: 900},
		{ID: "c", AtMS: 3000, Model: "m1", Upstream: "u2", Status: StatusFailed, DurationMS: 5000, ErrorClass: "timeout"},
		{ID: "d", AtMS: 4000, Model: "m1", Upstream: "u1", Status: StatusInterrupted},
	}
}

func idsOf(entries []Entry) []string {
	var out []string
	for _, entry := range entries {
		out = append(out, entry.ID)
	}
	return out
}

func equalIDs(got []Entry, want ...string) bool {
	ids := idsOf(got)
	if len(ids) != len(want) {
		return false
	}
	for index, id := range want {
		if ids[index] != id {
			return false
		}
	}
	return true
}

func TestQueryEntriesMatchesByModelAndUpstream(t *testing.T) {
	jar := queryFixture()
	if got := QueryEntries(jar, Query{Model: "m1"}); !equalIDs(got, "a", "c", "d") {
		t.Fatalf("model filter: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{Model: "m1", Upstream: "u1"}); !equalIDs(got, "a", "d") {
		t.Fatalf("model+upstream is an AND: %v", idsOf(got))
	}
	// Requested is what the client asked for, not what was used: they are
	// different questions and b is the only entry with a rewritten request.
	if got := QueryEntries(jar, Query{Requested: "alias"}); !equalIDs(got, "b") {
		t.Fatalf("requested filter: %v", idsOf(got))
	}
}

func TestQueryEntriesBoundsTimeHalfOpen(t *testing.T) {
	jar := queryFixture()
	// [1000, 3000) includes a and b but not c: two adjacent windows must not both
	// claim the entry on the boundary.
	if got := QueryEntries(jar, Query{SinceMS: 1000, UntilMS: 3000}); !equalIDs(got, "a", "b") {
		t.Fatalf("half-open window: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{SinceMS: 3000, UntilMS: 4000}); !equalIDs(got, "c") {
		t.Fatalf("adjacent window: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{UntilMS: 1000}); len(got) != 0 {
		t.Fatalf("an empty window must return nothing: %v", idsOf(got))
	}
}

func TestQueryEntriesTreatsCodesAsAnAlternativeSet(t *testing.T) {
	jar := queryFixture()
	if got := QueryEntries(jar, Query{Status: StatusFailed}); !equalIDs(got, "c") {
		t.Fatalf("status filter: %v", idsOf(got))
	}
	// An interrupted attempt never produced a result, so it is a status like any
	// other rather than an absence.
	if got := QueryEntries(jar, Query{Status: StatusInterrupted}); !equalIDs(got, "d") {
		t.Fatalf("interrupted filter: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{Codes: []string{"TIMEOUT"}}); !equalIDs(got, "c") {
		t.Fatalf("an error class matches case-insensitively: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{Codes: []string{"timeout", "refused"}}); !equalIDs(got, "c") {
		t.Fatalf("codes are an alternative set: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{Codes: []string{"refused"}}); len(got) != 0 {
		t.Fatalf("an unmatched code must return nothing: %v", idsOf(got))
	}
}

func TestQueryEntriesRefusesToRangeAnUnmeasuredDuration(t *testing.T) {
	// The interrupted entry has no duration. A range is a claim about a measured
	// value, so it must be excluded rather than treated as zero -- otherwise "all
	// fast requests" would include attempts that never finished.
	jar := queryFixture()
	if got := QueryEntries(jar, Query{MaxDurationMS: 1000}); !equalIDs(got, "a", "b") {
		t.Fatalf("upper bound: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{MinDurationMS: 100}); !equalIDs(got, "b", "c") {
		t.Fatalf("lower bound: %v", idsOf(got))
	}
	if got := QueryEntries(jar, Query{MinDurationMS: 100, MaxDurationMS: 1000}); !equalIDs(got, "b") {
		t.Fatalf("bounded range: %v", idsOf(got))
	}
}

func TestQueryEntriesZeroValueMatchesEverythingInOrder(t *testing.T) {
	// A zero query is what the existing export means, so it must not silently drop
	// anything; the order is the journal order and is part of the answer.
	jar := queryFixture()
	if got := QueryEntries(jar, Query{}); !equalIDs(got, "a", "b", "c", "d") {
		t.Fatalf("zero query: %v", idsOf(got))
	}
}
