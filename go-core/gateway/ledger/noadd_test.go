package ledger

import "testing"

// TestRepeatedResultForOneRequestNeverAddsUsage pins the ledger property the
// requirement states as "本地账本不重复相加".
//
// A request can produce more than one result line: a fallback attempt that fails
// before any byte is sent, then a member that succeeds. Today only the success
// carries usage, so nothing double counts — but that is a property of the call
// sites, not of the ledger. The ledger itself keeps one result per id and the
// later line wins, so a future caller that starts recording usage on a failed
// attempt overwrites rather than adds. This test is what makes that guarantee
// real instead of incidental.
func TestRepeatedResultForOneRequestNeverAddsUsage(t *testing.T) {
	ledger, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "req-1"
	if err := ledger.WriteIntent(Intent{ID: id, AtMS: 1, Token: "app", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	// The first attempt records usage and then the request is retried, so a second
	// result arrives for the same id.
	if err := ledger.WriteResult(Result{ID: id, Status: StatusFailed, Usage: map[string]int64{"input": 100}}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.WriteResult(Result{ID: id, Status: StatusOK, Usage: map[string]int64{"input": 40}}); err != nil {
		t.Fatal(err)
	}
	entries, err := ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("one request is one entry, whatever it took: %+v", entries)
	}
	// Whichever line wins, the total may not be the sum: 140 would mean the
	// ledger added two results for one request.
	if got := entries[0].Usage["input"]; got != 40 && got != 100 {
		t.Fatalf("a repeated result must replace, not add: %d", got)
	}
}
