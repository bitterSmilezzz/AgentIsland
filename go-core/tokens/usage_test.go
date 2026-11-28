package tokens

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestParseUsageLineMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Line      string  `json:"line"`
		Tokens    int64   `json:"tokens"`
		Cost      float64 `json:"cost"`
		Model     string  `json:"model"`
		ID        *string `json:"id"`
		CrossFile bool    `json:"crossFile"`
		Revisable bool    `json:"revisable"`
		TSMS      int64   `json:"tsMs"`
	}
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 3 {
		t.Fatalf("fixture: %v (%d)", err, len(rows))
	}
	for index, row := range rows {
		parsed, ok := ParseUsageLine(row.Line, 0)
		if !ok {
			t.Fatalf("case %d did not parse", index)
		}
		if parsed.Tokens != row.Tokens || parsed.Model != row.Model || parsed.CrossFile != row.CrossFile || parsed.Revisable != row.Revisable || parsed.TSMS != row.TSMS {
			t.Fatalf("case %d: %+v != %+v", index, parsed, row)
		}
		if math.Abs(parsed.Cost-row.Cost) > 1e-12 {
			t.Fatalf("cost %d: %v != %v", index, parsed.Cost, row.Cost)
		}
		if row.ID != nil && (parsed.ID == nil || *parsed.ID != *row.ID) {
			t.Fatalf("id %d: %v != %v", index, parsed.ID, row.ID)
		}
	}
}
