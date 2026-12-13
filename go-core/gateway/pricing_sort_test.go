package gateway

import "testing"

// The bill is rendered one row per model, so the row order must be stable across
// runs. Deleting the sort kept every earlier case green: they all use two or three
// models, and a small map usually iterates in a lucky order. Ten names make the
// ordering observable -- an unsorted map is essentially never in lexical order.
func TestBillByModelSortsModelNames(t *testing.T) {
	names := []string{"zeta", "alpha", "mu", "beta", "omega", "gamma", "delta", "kappa", "iota", "epsilon"}
	entries := make([]BillEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, BillEntry{Token: "t", Model: name, Usage: map[string]int64{"input": 1}})
	}
	bills := BillByModel(modelTable(t), nil, entries)
	want := []string{"alpha", "beta", "delta", "epsilon", "gamma", "iota", "kappa", "mu", "omega", "zeta"}
	if len(bills) != len(want) {
		t.Fatalf("one row per model: %+v", bills)
	}
	for index, expected := range want {
		if bills[index].Model != expected {
			t.Fatalf("row %d = %q, want %q (order must be lexical, not map iteration)", index, bills[index].Model, expected)
		}
	}
}

// Same shape as the model bill: one row per account, and the earlier cases use two
// or three accounts, so deleting the sort left them all green.
func TestBillByAccountSortsAccountNames(t *testing.T) {
	names := []string{"zeta", "alpha", "mu", "beta", "omega", "gamma", "delta", "kappa", "iota", "epsilon"}
	entries := make([]BillEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, BillEntry{Token: "t", Account: name, Usage: map[string]int64{"input": 1}})
	}
	bills := BillByAccount(modelTable(t), nil, entries)
	want := []string{"alpha", "beta", "delta", "epsilon", "gamma", "iota", "kappa", "mu", "omega", "zeta"}
	if len(bills) != len(want) {
		t.Fatalf("one row per account: %+v", bills)
	}
	for index, expected := range want {
		if bills[index].Account != expected {
			t.Fatalf("row %d = %q, want %q (order must be lexical, not map iteration)", index, bills[index].Account, expected)
		}
	}
}
