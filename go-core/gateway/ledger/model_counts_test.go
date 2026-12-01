package ledger

import "testing"

func TestCountModelsByIntentBucketsEmptyName(t *testing.T) {
	entries := []Entry{{Model: "", RequestID: "r1"}}
	gots := CountModelsByIntent(entries)
	if len(gots) != 1 || gots[0].Name != UnassignedModel {
		t.Fatalf("empty model: %+v", gots)
	}
}

func TestCountModelsByIntentPreservesRouteNames(t *testing.T) {
	entries := []Entry{
		{Model: "m", RequestID: "r1"},
		{Model: "m", RequestID: "r1"},
		{Model: "other", RequestID: "r2"},
	}
	gots := CountModelsByIntent(entries)
	if len(gots) != 2 || gots[0].Name != "m" || gots[0].Intents != 2 || gots[1].Name != "other" || gots[1].Intents != 1 {
		t.Fatalf("route model buckets: %+v", gots)
	}
}
