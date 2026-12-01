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
