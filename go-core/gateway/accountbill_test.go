package gateway

import "testing"

// TestBillByAccountGroupsFrozenAccount pins the grouping key: the account is
// read from the ledger entry, not from today's config, so relabelling an
// upstream cannot move an earlier charge.
func TestBillByAccountGroupsFrozenAccount(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "m", InputPerM: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	entries := []BillEntry{
		{Token: "a", Model: "m", Account: "team-a", Usage: map[string]int64{"input": 1_000_000}},
		{Token: "b", Model: "m", Account: "team-a", Usage: map[string]int64{"input": 500_000}},
		{Token: "c", Model: "m", Account: "team-b", Usage: map[string]int64{"input": 250_000}},
	}
	bills := BillByAccount(table, nil, entries)
	if len(bills) != 2 {
		t.Fatalf("two accounts, got %+v", bills)
	}
	byName := map[string]AccountBill{}
	for _, bill := range bills {
		byName[bill.Account] = bill
	}
	if byName["team-a"].Requests != 2 || byName["team-a"].Micro != 1_500_000 {
		t.Fatalf("team-a totals: %+v", byName["team-a"])
	}
	if byName["team-b"].Requests != 1 || byName["team-b"].Micro != 250_000 {
		t.Fatalf("team-b totals: %+v", byName["team-b"])
	}
}

// TestBillByAccountKeepsUnlabelledSpendVisible pins the bucket: an upstream that
// declared no account still shows up, named, rather than vanishing from a total
// that looks complete.
func TestBillByAccountKeepsUnlabelledSpendVisible(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "m", InputPerM: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	bills := BillByAccount(table, nil, []BillEntry{
		{Token: "a", Model: "m", Account: "team-a", Usage: map[string]int64{"input": 1_000_000}},
		{Token: "b", Model: "m", Usage: map[string]int64{"input": 1_000_000}},
	})
	if len(bills) != 2 {
		t.Fatalf("the unlabelled bucket must be listed: %+v", bills)
	}
	var unassigned *AccountBill
	for i := range bills {
		if bills[i].Account == UnassignedAccount {
			unassigned = &bills[i]
		}
	}
	if unassigned == nil || unassigned.Micro != 1_000_000 {
		t.Fatalf("unlabelled spend must stay visible: %+v", bills)
	}
}
