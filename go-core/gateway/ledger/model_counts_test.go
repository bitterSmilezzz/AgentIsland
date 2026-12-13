package ledger

import "testing"

func TestCountModelRecordsBucketsEmptyName(t *testing.T) {
	entries := []Entry{{Model: "", RequestID: "r1"}}
	gots := CountModelRecords(entries)
	if len(gots) != 1 || gots[0].Name != UnassignedModel {
		t.Fatalf("empty model: %+v", gots)
	}
}

func TestCountModelRecordsPreservesRouteNames(t *testing.T) {
	entries := []Entry{
		{Model: "m", RequestID: "r1"},
		{Model: "m", RequestID: "r1"},
		{Model: "other", RequestID: "r2"},
	}
	gots := CountModelRecords(entries)
	if len(gots) != 2 || gots[0].Name != "m" || gots[0].Records != 2 || gots[1].Name != "other" || gots[1].Records != 1 {
		t.Fatalf("route model buckets: %+v", gots)
	}
}

// The panel lists one row per route model, so the order has to be stable across
// runs. It was not: deleting the sort kept every existing case green, because a
// two-element map iteration usually happens to land right. Many buckets make the
// ordering observable -- with ten names, an unsorted map is essentially never in
// lexical order -- and the assertion is the sort itself, not an accident of which
// key the runtime picked first.
func TestCountModelRecordsSortsNames(t *testing.T) {
	names := []string{"zeta", "alpha", "mu", "beta", "omega", "gamma", "delta", "kappa", "iota", "epsilon"}
	entries := make([]Entry, 0, len(names))
	for _, name := range names {
		entries = append(entries, Entry{Model: name, RequestID: name})
	}
	gots := CountModelRecords(entries)
	if len(gots) != len(names) {
		t.Fatalf("one bucket per model: %+v", gots)
	}
	want := []string{"alpha", "beta", "delta", "epsilon", "gamma", "iota", "kappa", "mu", "omega", "zeta"}
	for index, expected := range want {
		if gots[index].Name != expected {
			t.Fatalf("row %d = %q, want %q (order must be lexical, not map iteration)", index, gots[index].Name, expected)
		}
	}
}
