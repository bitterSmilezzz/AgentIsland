package gateway

import "testing"

func TestPriceHistoryPicksTheEffectiveTable(t *testing.T) {
	old := []Price{{Model: "m", InputPerM: 100}}
	next := []Price{{Model: "m", InputPerM: 200}}
	h, err := NewPriceHistory([]PriceVersion{
		{EffectiveAtMS: 1000, Prices: old},
		{EffectiveAtMS: 3000, Prices: next},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at    int64
		price int64
		ok    bool
	}{{999, 0, false}, {1000, 100, true}, {2999, 100, true}, {3000, 200, true}, {9000, 200, true}} {
		table, ok := h.At(c.at)
		if ok != c.ok {
			t.Fatalf("at %d: ok=%v want %v", c.at, ok, c.ok)
		}
		if ok {
			tier, _ := table.Tier("m")
			if tier.InputPerM != c.price {
				t.Fatalf("at %d: price=%d want %d", c.at, tier.InputPerM, c.price)
			}
		}
	}
}

func TestPriceHistoryRefusesBadVersions(t *testing.T) {
	for _, c := range []struct {
		name string
		v    []PriceVersion
		want string
	}{
		{"empty version", []PriceVersion{{EffectiveAtMS: 1}}, PriceHistoryEmpty},
		{"duplicate time", []PriceVersion{{EffectiveAtMS: 1, Prices: []Price{{Model: "m"}}}, {EffectiveAtMS: 1, Prices: []Price{{Model: "m"}}}}, PriceHistoryDuplicate},
		{"negative price", []PriceVersion{{EffectiveAtMS: 1, Prices: []Price{{Model: "m", InputPerM: -1}}}}, PriceNegative},
	} {
		if _, err := NewPriceHistory(c.v); err == nil || !contains(err.Error(), c.want) {
			t.Fatalf("%s: err=%v want %s", c.name, err, c.want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestPriceHistoryBillDoesNotRewriteOldEntries pins the billing promise:
// adding a new price version cannot change what an earlier request cost.
func TestPriceHistoryBillDoesNotRewriteOldEntries(t *testing.T) {
	h, err := NewPriceHistory([]PriceVersion{
		{EffectiveAtMS: 1000, Prices: []Price{{Model: "m", InputPerM: 100}}},
		{EffectiveAtMS: 3000, Prices: []Price{{Model: "m", InputPerM: 900}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	current, _ := NewPriceTable([]Price{{Model: "m", InputPerM: 900}})
	entries := []BillEntry{
		{Token: "t", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 1_000_000}},
		{Token: "t", Model: "m", AtMS: 3000, Usage: map[string]int64{"input": 1_000_000}},
		// Predates every version: must be listed as unpriced, not charged 900.
		{Token: "t", Model: "m", AtMS: 1, Usage: map[string]int64{"input": 1_000_000}},
	}
	bills := BillByTokenWithHistory(current, h, entries)
	if len(bills) != 1 {
		t.Fatalf("bills: %+v", bills)
	}
	got := bills[0]
	if got.Micro != 1000 {
		t.Fatalf("old entry was repriced at the new rate: micro=%d want 1000", got.Micro)
	}
	if got.Requests != 3 || got.Unpriced != 1 {
		t.Fatalf("requests/unpriced: %+v", got)
	}
}

// TestEmptyPriceHistoryKeepsTheCurrentTable pins the trap this fixed: an empty
// price_history list in a config means "no history declared", which must keep
// the current table authoritative. Before the fix it unpriced every request,
// so adding an empty block to config.yaml silently zeroed the bill.
func TestEmptyPriceHistoryKeepsTheCurrentTable(t *testing.T) {
	h, err := NewPriceHistory(nil)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := NewPriceTable([]Price{{Model: "m", InputPerM: 100}})
	entries := []BillEntry{{Token: "t", Model: "m", AtMS: 5000, Usage: map[string]int64{"input": 1_000_000}}}
	bills := BillByTokenWithHistory(current, h, entries)
	if len(bills) != 1 || bills[0].Micro != 100 || bills[0].Unpriced != 0 {
		t.Fatalf("an empty history must not unprice anything: %+v", bills)
	}
}
