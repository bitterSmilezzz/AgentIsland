package gateway

import "testing"

// BillByToken returns one row per token, and the caller renders them in that order.
// Deleting the sort kept every earlier case green: they use two or three tokens, and
// a small map usually iterates in a lucky order. Ten tokens make it observable.
func TestBillByTokenSortsTokenNames(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "*", InputPerM: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"zeta", "alpha", "mu", "beta", "omega", "gamma", "delta", "kappa", "iota", "epsilon"}
	entries := make([]BillEntry, 0, len(names))
	// One distinct model per token so the entries land in different price-table
	// groups: tokenOrder is built as those groups merge, and merging follows a map
	// walk. Reusing one model puts everything in one group and hides the ordering.
	for _, name := range names {
		entries = append(entries, BillEntry{Token: name, Model: "model-" + name, Usage: map[string]int64{"input": 1}})
	}
	bills := BillByToken(table, entries)
	want := []string{"alpha", "beta", "delta", "epsilon", "gamma", "iota", "kappa", "mu", "omega", "zeta"}
	if len(bills) != len(want) {
		t.Fatalf("one row per token: %+v", bills)
	}
	for index, expected := range want {
		if bills[index].Token != expected {
			t.Fatalf("row %d = %q, want %q (order must be lexical, not map iteration)", index, bills[index].Token, expected)
		}
	}
}

// The sort in question lives in BillByTokenWithHistory, not BillByToken: entries
// are priced per historical table and then merged, and tokenOrder is built as
// those groups merge -- that order follows the table map. Reusing one table puts
// everything in one group and hides the ordering, so this fixture declares two
// tables across a history boundary and ten tokens split between them.
func TestBillByTokenWithHistorySortsTokenNames(t *testing.T) {
	newer, err := NewPriceTable([]Price{{Model: "*", InputPerM: 2_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	history, err := NewPriceHistory([]PriceVersion{
		{EffectiveAtMS: 0, Prices: []Price{{Model: "*", InputPerM: 1_000_000}}},
		{EffectiveAtMS: 100, Prices: []Price{{Model: "*", InputPerM: 2_000_000}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"zeta", "alpha", "mu", "beta", "omega", "gamma", "delta", "kappa", "iota", "epsilon"}
	entries := make([]BillEntry, 0, len(names))
	for index, name := range names {
		entries = append(entries, BillEntry{
			Token: name, Model: "model-" + name, AtMS: int64(index * 20),
			Usage: map[string]int64{"input": 1},
		})
	}
	bills := BillByTokenWithHistory(newer, history, entries)
	want := []string{"alpha", "beta", "delta", "epsilon", "gamma", "iota", "kappa", "mu", "omega", "zeta"}
	if len(bills) != len(want) {
		t.Fatalf("one row per token: %+v", bills)
	}
	for index, expected := range want {
		if bills[index].Token != expected {
			t.Fatalf("row %d = %q, want %q (order must be lexical, not map iteration)", index, bills[index].Token, expected)
		}
	}
}
