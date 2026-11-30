package gateway

import (
	"math"
	"testing"
)

// One concentrated audit of the billing chain: the parts of a usage report,
// the per-rate conversion, the sum of rates, and the sum across models.
// Every one of them can wrap, and a wrapped amount is worse than a saturated
// one because perMillion reads negatives as zero.
func TestBillingBoundariesStayNonNegative(t *testing.T) {
	// A) cached + cache_write larger than input: the plain part must be zero,
	// not a wrapped huge positive.
	if c := chargesOf(map[string]int64{"input": 0, "cached_input": 8e18, "cache_write_input": 8e18}); c.Input != 0 {
		t.Fatalf("contradictory parts must clamp to zero input, got %d", c.Input)
	}
	// B) A product that fits is priced exactly, not saturated by accident.
	// The split keeps the remainder, so the exact floor is (MaxInt64*4)/1e6;
	// every term fits and nothing saturates.
	want := int64(math.MaxInt64/1_000_000*4 + math.MaxInt64%1_000_000*4/1_000_000)
	if got := perMillion(math.MaxInt64, 4); got != want {
		t.Fatalf("a product inside int64 must be exact, got %d want %d", got, want)
	}
	// C) The sum of several rates saturates instead of going negative.
	table, err := NewPriceTable([]Price{{Model: "m", InputPerM: math.MaxInt64, OutputPerM: math.MaxInt64}})
	if err != nil {
		t.Fatal(err)
	}
	if cost := table.priceAccumulated("m", Charges{Input: 1e6, Output: 1e6}); cost.Micro != math.MaxInt64 {
		t.Fatalf("the sum of rates must saturate, got %d", cost.Micro)
	}
	// D) The same through a bill: two requests must not wrap the total.
	entries := []BillEntry{
		{Token: "t", Model: "m", AtMS: 1, Usage: map[string]int64{"input": 1e6}},
		{Token: "t", Model: "m", AtMS: 1, Usage: map[string]int64{"input": 1e6}},
	}
	if bills := BillByToken(table, entries); bills[0].Micro != math.MaxInt64 {
		t.Fatalf("the bill total must saturate, got %d", bills[0].Micro)
	}
}
