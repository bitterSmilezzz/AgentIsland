package gateway

import "testing"

// TestBillChargesSpeechPerCharacter pins the money for speech. Speech is quoted
// per character, and a token-only table priced every speech request at nothing
// while the bill still looked complete.
func TestBillChargesSpeechPerCharacter(t *testing.T) {
	table, err := NewPriceTable([]Price{{Model: "*", CharPerM: 15_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	entries := []BillEntry{
		{Token: "app", Model: "tts", Usage: map[string]int64{"characters": 1_000_000}},
		{Token: "app", Model: "tts", Usage: map[string]int64{"characters": 500_000}},
	}
	bills := BillByToken(table, entries)
	if len(bills) != 1 {
		t.Fatalf("one token, one bill: %+v", bills)
	}
	// 1.5 million characters at 15 units per million.
	if bills[0].Micro != 22_500_000 {
		t.Fatalf("characters must be charged: %d", bills[0].Micro)
	}
	if bills[0].Unpriced != 0 {
		t.Fatalf("a covered model is not unpriced: %+v", bills[0])
	}
}

// TestBillChargesAllThreeUnitsTogether pins that one request can be billed by
// tokens, pictures and characters at once. Each unit is a separate quantity and
// dropping any of them would understate an invoice while looking finished.
func TestBillChargesAllThreeUnitsTogether(t *testing.T) {
	table, err := NewPriceTable([]Price{{
		Model: "*", InputPerM: 1_000_000, PerImage: 5_000_000, CharPerM: 15_000_000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	usage := map[string]int64{"input": 2_000_000, "images": 1, "characters": 1_000_000}
	bills := BillByToken(table, []BillEntry{{Token: "app", Model: "m", Usage: usage}})
	if len(bills) != 1 {
		t.Fatalf("one bill: %+v", bills)
	}
	want := int64(2_000_000 + 5_000_000 + 15_000_000)
	if bills[0].Micro != want {
		t.Fatalf("all three units must be charged: got %d want %d", bills[0].Micro, want)
	}
}

// TestPriceRefusesNegativeCharRate pins the load-time refusal: a negative rate
// would credit money for synthesizing speech.
func TestPriceRefusesNegativeCharRate(t *testing.T) {
	if _, err := NewPriceTable([]Price{{Model: "*", CharPerM: -1}}); err == nil {
		t.Fatal("a negative per-character price must be refused")
	}
}
