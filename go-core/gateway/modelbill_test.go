package gateway

import "testing"

func modelTable(t *testing.T) *PriceTable {
	t.Helper()
	table, err := NewPriceTable([]Price{{Model: "m", InputPerM: 1000000}})
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// TestBillByModelUsesTheRouteName pins the grouping key: the bill is keyed on
// the route model the price table prices, not on an upstream spelling a
// candidate may override.
func TestBillByModelUsesTheRouteName(t *testing.T) {
	table := modelTable(t)
	entries := []BillEntry{
		{Token: "t", Model: "m", Usage: map[string]int64{"input": 1000000}},
		{Token: "t", Model: "m", Usage: map[string]int64{"input": 1000000}},
		{Token: "t", Model: "other", Usage: map[string]int64{"input": 500000}},
	}
	bills := BillByModel(table, nil, entries)
	if len(bills) != 2 {
		t.Fatalf("two models, got %+v", bills)
	}
	if bills[0].Model != "m" || bills[0].Requests != 2 || bills[0].Micro != 2000000 {
		t.Fatalf("route model totals: %+v", bills[0])
	}
	if bills[1].Model != "other" || bills[1].Requests != 1 {
		t.Fatalf("second model: %+v", bills[1])
	}
}

// TestBillByModelKeepsUnlabelledVisible keeps the empty model counted under a
// named bucket instead of vanishing from the total.
func TestBillByModelKeepsUnlabelledVisible(t *testing.T) {
	bills := BillByModel(modelTable(t), nil, []BillEntry{{Token: "t", Model: ""}})
	if len(bills) != 1 || bills[0].Model != UnassignedModel || bills[0].Unpriced != 1 {
		t.Fatalf("an empty model is unpriced and visible: %+v", bills)
	}
}
