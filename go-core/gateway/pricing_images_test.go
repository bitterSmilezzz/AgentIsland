package gateway

import "testing"

// TestBillChargesImagesPerPicture pins the money: an image request used to cost
// nothing because the price table only knew per-million-token rates, so the one
// expensive endpoint in the family was the one the bill could not see.
func TestBillChargesImagesPerPicture(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "*", PerImage: 40_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	entries := []BillEntry{
		{Token: "app", Model: "dall-e", Usage: map[string]int64{"images": 3}},
		{Token: "app", Model: "dall-e", Usage: map[string]int64{"images": 1}},
	}
	bills := BillByToken(table, entries)
	if len(bills) != 1 {
		t.Fatalf("one token, one bill: %+v", bills)
	}
	// 4 pictures at 40 currency-units each.
	if bills[0].Micro != 4*40_000_000 {
		t.Fatalf("four pictures must cost four pictures: %d", bills[0].Micro)
	}
	if bills[0].Unpriced != 0 {
		t.Fatalf("a covered model is not unpriced: %+v", bills[0])
	}
}

// TestBillChargesTokensAndPicturesTogether pins that a provider billing both is
// not silently split: one request can report tokens and pictures, and a bill
// that dropped either half would understate the invoice.
func TestBillChargesTokensAndPicturesTogether(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "*", InputPerM: 1_000_000, PerImage: 5_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	usage := map[string]int64{"input": 2_000_000, "images": 1}
	bills := BillByToken(table, []BillEntry{{Token: "app", Model: "m", Usage: usage}})
	if len(bills) != 1 {
		t.Fatalf("one bill: %+v", bills)
	}
	// 2M input tokens at 1 unit per million = 2 units, plus one 5-unit picture.
	want := int64(2_000_000 + 5_000_000)
	if bills[0].Micro != want {
		t.Fatalf("tokens and pictures must both be charged: got %d want %d", bills[0].Micro, want)
	}
}

// TestPriceRefusesNegativePerImage pins the load-time refusal: a negative rate
// would credit money for producing pictures.
func TestPriceRefusesNegativePerImage(t *testing.T) {
	if _, err := NewPriceTable([]Price{{Model: "*", PerImage: -1}}); err == nil {
		t.Fatal("a negative per-image price must be refused")
	}
}
