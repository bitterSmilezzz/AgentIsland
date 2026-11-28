package cost

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestRatesMatchRustTable(t *testing.T) {
	data, err := os.ReadFile("testdata/rates.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Pattern string  `json:"pattern"`
		Input   float64 `json:"input"`
		Output  float64 `json:"output"`
		Blended float64 `json:"blended"`
		Cost    float64 `json:"cost"`
	}
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) != len(KnownRates) {
		t.Fatalf("fixture: %v (%d)", err, len(rows))
	}
	for index, row := range rows {
		if KnownRates[index].Pattern != row.Pattern {
			t.Fatalf("order %d: %s != %s", index, KnownRates[index].Pattern, row.Pattern)
		}
		if KnownRates[index].Rate.InputPerMillion != row.Input || KnownRates[index].Rate.OutputPerMillion != row.Output {
			t.Fatalf("rate %s: %+v", row.Pattern, KnownRates[index].Rate)
		}
		if math.Abs(KnownRates[index].Rate.BlendedPerToken()-row.Blended) > 1e-15 {
			t.Fatalf("blended %s: %.18f != %.18f", row.Pattern, KnownRates[index].Rate.BlendedPerToken(), row.Blended)
		}
		value := EstimateCost(row.Pattern, 1_000_000)
		if value == nil || math.Abs(*value-row.Cost) > 1e-9 {
			t.Fatalf("cost %s: %v != %v", row.Pattern, value, row.Cost)
		}
	}
}

func TestRatePrecedenceAndUnknown(t *testing.T) {
	mini, ok := RateFor("gpt-4o-mini-2024")
	if !ok || mini.InputPerMillion != 0.15 {
		t.Fatalf("mini: %+v", mini)
	}
	if _, ok := RateFor("totally-unknown"); ok {
		t.Fatal("unknown model must not get a rate")
	}
	if value := EstimateCost("unknown", 100); value != nil {
		t.Fatal("unknown model must not get a cost")
	}
}
