package ledger

import "testing"

func TestCountAccountsByIntentBucketsUnlabelled(t *testing.T) {
	entries := []Entry{
		{Account: "team-a", RequestID: "r1"},
		{Account: "team-a", RequestID: "r1"},
		{Account: "", RequestID: "r2"},
	}
	gots := CountAccountsByIntent(entries)
	if len(gots) != 2 {
		t.Fatalf("two buckets, got %+v", gots)
	}
	if gots[0].Name != UnassignedAccount || gots[0].Intents != 1 {
		t.Fatalf("unlabelled must be visible: %+v", gots[0])
	}
	if gots[1].Name != "team-a" || gots[1].Intents != 2 {
		t.Fatalf("team-a counted: %+v", gots[1])
	}
}
