package forecast

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestEvaluateMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/forecast.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Tokens24h   int64    `json:"tokens24h"`
		Cost24h     *float64 `json:"cost24h"`
		DailyBudget int64    `json:"dailyBudget"`
		NowMS       int64    `json:"nowMs"`
		Report      Report   `json:"report"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil || len(fixtures) != 5 {
		t.Fatalf("fixture: %v (%d)", err, len(fixtures))
	}
	for index, fixture := range fixtures {
		cost := 0.0
		if fixture.Cost24h == nil {
			cost = math.Inf(1)
		} else {
			cost = *fixture.Cost24h
		}
		got := Evaluate(fixture.Tokens24h, cost, fixture.DailyBudget, time.UnixMilli(fixture.NowMS))
		if !reflect.DeepEqual(got, fixture.Report) {
			t.Fatalf("case %d: got %+v want %+v", index, got, fixture.Report)
		}
	}
}
