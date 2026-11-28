package duration

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestMatchesRustFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/stats.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Totals   [][]any `json:"totals"`
		Averages [][]any `json:"averages"`
		Stats    Stats   `json:"stats"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, row := range fixture.Totals {
		seconds := row[0].(float64)
		if got := FormattedTotal(seconds); got != row[1].(string) {
			t.Fatalf("total %.0f: %s", seconds, got)
		}
	}
	for _, row := range fixture.Averages {
		seconds := row[0].(float64)
		if got := FormattedAverage(seconds); got != row[1].(string) {
			t.Fatalf("average %.0f: %s", seconds, got)
		}
	}
	tracker := NewTracker()
	now := int64(1781488800000)
	tracker.Record("agent", 10, now-1_000)
	tracker.Record("agent", 20, now-2_000)
	tracker.Record("agent", 999, now-DefaultWindowMS-1)
	stats := tracker.Stats("agent", DefaultWindowMS, now)
	if stats.TaskCount != fixture.Stats.TaskCount || math.Abs(stats.TotalWorkTime-fixture.Stats.TotalWorkTime) > 1e-9 || math.Abs(stats.AverageDuration-fixture.Stats.AverageDuration) > 1e-9 || math.Abs(stats.MaxDuration-fixture.Stats.MaxDuration) > 1e-9 || stats.FormattedTotalTime != fixture.Stats.FormattedTotalTime || stats.FormattedAverage != fixture.Stats.FormattedAverage {
		t.Fatalf("stats: %+v != %+v", stats, fixture.Stats)
	}
}
