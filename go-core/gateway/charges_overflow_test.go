package gateway

import (
	"math"
	"testing"
)

// A wrapped token count is worse than a saturated one: perMillion reads
// negatives as zero, so one overflow would silently drop the whole bill.
// Every count saturates at MaxInt64 instead of wrapping.
func TestChargesAddSaturates(t *testing.T) {
	c := Charges{Input: 8e18, Cached: 8e18, CacheWrite: 8e18, Output: 8e18, Reasoning: 8e18}
	c.Add(Charges{Input: 8e18, Cached: 8e18, CacheWrite: 8e18, Output: 8e18, Reasoning: 8e18})
	for name, got := range map[string]int64{
		"input": c.Input, "cached": c.Cached, "cache_write": c.CacheWrite,
		"output": c.Output, "reasoning": c.Reasoning,
	} {
		if got != math.MaxInt64 {
			t.Fatalf("%s must saturate, got %d", name, got)
		}
	}
}

func TestChargesAddKeepsNormalCounts(t *testing.T) {
	c := Charges{Input: 100, Output: 20}
	c.Add(Charges{Input: 50, Cached: 10, Output: 5})
	if c.Input != 150 || c.Cached != 10 || c.Output != 25 {
		t.Fatalf("normal counts must add exactly: %+v", c)
	}
}
