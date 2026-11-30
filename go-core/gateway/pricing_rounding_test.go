package gateway

import "testing"

// Rounding per request loses real money. At 150 micro-units per million tokens,
// each of a thousand requests carrying a thousand tokens had a share below one
// micro-unit, so every share floored to zero and the bill was 0 while the same
// million tokens in one request cost 150. Counts are now summed before the
// single conversion, so the error is bounded by one micro-unit per rate.
func TestBillRoundsOncePerGroupNotPerRequest(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "m", InputPerM: 150}})
	if err != nil {
		t.Fatal(err)
	}
	const requests, tokensEach = 1000, 1000
	entries := make([]BillEntry, 0, requests)
	for i := 0; i < requests; i++ {
		entries = append(entries, BillEntry{Token: "t", Model: "m", AtMS: 1, Usage: map[string]int64{"input": tokensEach}})
	}
	bills := BillByToken(table, entries)
	if len(bills) != 1 {
		t.Fatalf("one token expected: %+v", bills)
	}
	if bills[0].Micro != 150 {
		t.Fatalf("the same tokens must cost the same however they are split: micro=%d", bills[0].Micro)
	}
	// One request with the same total must agree exactly.
	one := []BillEntry{{Token: "t", Model: "m", AtMS: 1, Usage: map[string]int64{"input": requests * tokensEach}}}
	if got := BillByToken(table, one)[0].Micro; got != bills[0].Micro {
		t.Fatalf("split and single disagree: %d vs %d", bills[0].Micro, got)
	}
}

// A token whose entries cover several models keeps them apart: each model is
// converted against its own tier once, never against another tier by mistake.
func TestBillAccumulatesPerModelNotAcrossModels(t *testing.T) {
	table, err := NewPriceTable([]Price{
		{Model: "cheap", InputPerM: 150},
		{Model: "dear", InputPerM: 500},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []BillEntry{
		{Token: "t", Model: "cheap", AtMS: 1, Usage: map[string]int64{"input": 1_000_000}},
		{Token: "t", Model: "dear", AtMS: 1, Usage: map[string]int64{"input": 1_000_000}},
	}
	bills := BillByToken(table, entries)
	// 1e6 tokens at 150 -> 150 micro, and 1e6 at 500 -> 500 micro: 650 total.
	// Converting both counts against one tier would give either 300 (150 twice)
	// or 1000 (500 twice), so the total itself is the check.
	if bills[0].Micro != 650 {
		t.Fatalf("each model must be converted against its own tier: micro=%d", bills[0].Micro)
	}
	if bills[0].Requests != 2 {
		t.Fatalf("both requests count: %+v", bills[0])
	}
}
