package gateway

import "testing"

func priced(t *testing.T, prices ...Price) *PriceTable {
	t.Helper()
	table, err := NewPriceTable(prices)
	if err != nil {
		t.Fatalf("price table: %v", err)
	}
	return table
}

// TestPricingDoesNotChargeOneTokenTwice is the reason the cached parts are
// subtracted: input tokens are a total, and cached tokens are a subset of it.
// Charging the total at the full rate and the cache at its own rate bills those
// tokens twice.
func TestPricingDoesNotChargeOneTokenTwice(t *testing.T) {
	table := priced(t, Price{Model: "m", InputPerM: 3_000_000, CachedInputPerM: 300_000, OutputPerM: 15_000_000})
	// 1000 input of which 400 cached, 100 output. Per million: 600*3 = 1800,
	// 400*0.3 = 120, 100*15 = 1500 micro-units.
	cost := table.priceCharges("m", map[string]int64{"input": 1000, "cached_input": 400, "output": 100})
	if !cost.Priced {
		t.Fatal("the tier must price this model")
	}
	if cost.Input != 600 || cost.Cached != 400 || cost.Output != 100 {
		t.Fatalf("the parts must add back to the total: %+v", cost)
	}
	if want := int64(1800 + 120 + 1500); cost.Micro != want {
		t.Fatalf("cost %d, want %d (one token must not be charged twice)", cost.Micro, want)
	}
}

// TestPricingRoundsDown keeps a bill from ever overstating.
func TestPricingRoundsDown(t *testing.T) {
	// Price 1 micro-unit per million tokens: one token is 1e-6 of that, which
	// must round down to nothing rather than up to a charge.
	table := priced(t, Price{Model: "m", InputPerM: 1})
	cost := table.priceCharges("m", map[string]int64{"input": 1})
	if cost.Micro != 0 {
		t.Fatalf("a fraction of a micro-unit must round down, got %d", cost.Micro)
	}
	// And a whole unit is a whole unit at a price where the division is exact.
	whole := priced(t, Price{Model: "m", InputPerM: 1_000_000})
	if got := whole.priceCharges("m", map[string]int64{"input": 1}).Micro; got != 1 {
		t.Fatalf("one token at 1e6 per million is 1 micro-unit, got %d", got)
	}
	// A half micro-unit is the case that tells truncation from rounding: with
	// 3 tokens at 500_000 per million the exact charge is 1.5, and a bill may
	// only ever understate, so it must truncate to 1 and never round to 2.
	half := priced(t, Price{Model: "m", InputPerM: 500_000})
	if got := half.priceCharges("m", map[string]int64{"input": 3}).Micro; got != 1 {
		t.Fatalf("a half micro-unit must truncate to 1, got %d", got)
	}
}

// TestReasoningIsBilledOnce pins the double-billing trap: reasoning tokens are
// already inside output, so they only carry their own rate when the tier says so.
func TestReasoningIsBilledOnce(t *testing.T) {
	withoutOwnRate := priced(t, Price{Model: "m", OutputPerM: 10_000_000})
	cost := withoutOwnRate.priceCharges("m", map[string]int64{"output": 1000, "reasoning": 400})
	if want := int64(10_000); cost.Micro != want {
		t.Fatalf("reasoning inside output must not be billed twice: %d, want %d", cost.Micro, want)
	}
	withOwnRate := priced(t, Price{Model: "m", OutputPerM: 10_000_000, ReasoningPerM: 20_000_000})
	cost = withOwnRate.priceCharges("m", map[string]int64{"output": 1000, "reasoning": 400})
	if want := int64(10_000 + 8_000); cost.Micro != want {
		t.Fatalf("a declared reasoning rate must apply: %d, want %d", cost.Micro, want)
	}
}

// TestUnpricedModelIsListedNotZero is the boundary a bill must not blur: a
// model with no tier has no cost, and the total says so instead of looking
// complete.
func TestUnpricedModelIsListedNotZero(t *testing.T) {
	table := priced(t, Price{Model: "priced", InputPerM: 1_000_000})
	cost := table.priceCharges("unknown", map[string]int64{"input": 1000})
	if cost.Priced || cost.Micro != 0 {
		t.Fatalf("an unknown model must be unpriced: %+v", cost)
	}
	bills := BillByToken(table, []BillEntry{
		{Token: "a", Model: "priced", Usage: map[string]int64{"input": 1000}},
		{Token: "a", Model: "unknown", Usage: map[string]int64{"input": 5000}},
		{Token: "a", Model: "priced", Usage: nil},
	})
	if len(bills) != 1 {
		t.Fatalf("one token, one bill: %+v", bills)
	}
	if bills[0].Requests != 3 || bills[0].Unpriced != 2 {
		t.Fatalf("unpriced entries must be counted separately: %+v", bills[0])
	}
	// 1000 input tokens at 1_000_000 micro-units per million is exactly 1000.
	if bills[0].Micro != 1000 {
		t.Fatalf("only the priced entry contributes: %+v", bills[0])
	}
	if bills[0].Usage["input"] != 1000 {
		t.Fatalf("the usage total must only sum priced entries: %+v", bills[0].Usage)
	}
}

// TestFallbackTierCoversEverything pins the "*" tier, and that an exact tier
// wins over it.
func TestFallbackTierCoversEverything(t *testing.T) {
	table := priced(t,
		Price{Model: "*", InputPerM: 1_000_000},
		Price{Model: "premium", InputPerM: 5_000_000},
	)
	if tier, ok := table.Tier("anything"); !ok || tier.Model != "*" {
		t.Fatalf("the fallback must cover an unknown model: %+v %v", tier, ok)
	}
	if tier, ok := table.Tier("premium"); !ok || tier.Model != "premium" {
		t.Fatalf("an exact tier must win: %+v %v", tier, ok)
	}
}

// TestPriceTableRefusals pins the load-time refusals: a negative or duplicated
// price cannot produce a bill anyone can explain.
func TestPriceTableRefusals(t *testing.T) {
	cases := []struct {
		name   string
		prices []Price
		code   string
	}{
		{"negative input", []Price{{Model: "m", InputPerM: -1}}, PriceNegative},
		{"negative output", []Price{{Model: "m", OutputPerM: -1}}, PriceNegative},
		{"duplicate tier", []Price{{Model: "m"}, {Model: "m"}}, PriceDuplicateTier},
		{"duplicate fallback", []Price{{Model: "*"}, {Model: "*"}}, PriceDuplicateTier},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewPriceTable(tc.prices)
			refusal, ok := err.(*PriceRefusal)
			if !ok || refusal.Code != tc.code {
				t.Fatalf("want %q, got %v", tc.code, err)
			}
		})
	}
}

// TestBillGroupsByToken keeps two tokens from sharing a total.
func TestBillGroupsByToken(t *testing.T) {
	table := priced(t, Price{Model: "m", InputPerM: 1_000_000})
	bills := BillByToken(table, []BillEntry{
		{Token: "b", Model: "m", Usage: map[string]int64{"input": 2_000_000}},
		{Token: "a", Model: "m", Usage: map[string]int64{"input": 1_000_000}},
	})
	if len(bills) != 2 || bills[0].Token != "a" || bills[1].Token != "b" {
		t.Fatalf("bills must be per token and ordered: %+v", bills)
	}
	// 1M and 2M input tokens at 1_000_000 per million.
	if bills[0].Micro != 1_000_000 || bills[1].Micro != 2_000_000 {
		t.Fatalf("each token is priced on its own usage: %+v", bills)
	}
}
