package gateway

import "testing"

func TestBillByProjectGroupsFrozenProject(t *testing.T) {
	current, _ := NewPriceTable([]Price{{Model: "m", InputPerM: 100}})
	entries := []BillEntry{
		{Token: "t1", Project: "alpha", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 1_000_000}},
		{Token: "t2", Project: "alpha", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 2_000_000}},
		{Token: "t1", Project: "beta", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 3_000_000}},
		{Token: "t3", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 4_000_000}},
	}
	bills := BillByProject(current, nil, entries)
	if len(bills) != 3 {
		t.Fatalf("alpha, beta and unassigned expected: %+v", bills)
	}
	if bills[0].Project != UnassignedProject || bills[1].Project != "alpha" || bills[2].Project != "beta" {
		t.Fatalf("projects must be sorted and name the unassigned group: %+v", bills)
	}
	if bills[1].Requests != 2 || bills[1].Micro != 300 {
		t.Fatalf("alpha: %+v", bills[1])
	}
	if bills[0].Requests != 1 || bills[0].Micro != 400 {
		t.Fatalf("unassigned: %+v", bills[0])
	}
}

// A project is frozen in the ledger. The bill reads entry.Project, not the
// token's current project, so a config edit cannot move an old request.
func TestBillByProjectUsesFrozenValue(t *testing.T) {
	current, _ := NewPriceTable([]Price{{Model: "m", InputPerM: 100}})
	// The ledger says alpha even though the token is now in beta.
	entries := []BillEntry{{Token: "t", Project: "alpha", Model: "m", AtMS: 1000, Usage: map[string]int64{"input": 1_000_000}}}
	bills := BillByProject(current, nil, entries)
	if len(bills) != 1 || bills[0].Project != "alpha" {
		t.Fatalf("frozen project was ignored: %+v", bills)
	}
}
