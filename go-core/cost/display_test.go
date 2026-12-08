package cost

import (
	"testing"
)

// FormatCost is what the bill and the panels print, and it had no test: the
// rate table was pinned but the number the user reads was not. Two of its
// branches are easy to get wrong in opposite directions — a real cost below a
// cent must not print as $0.00 (that reads as free), and a zero or negative
// value must stay blank rather than print a price that does not exist.
func TestFormatCostSeparatesUncostedFromUnderACent(t *testing.T) {
	if got := FormatCost(0); got != "" {
		t.Fatalf("a zero cost must stay blank, got %q", got)
	}
	if got := FormatCost(-1); got != "" {
		t.Fatalf("a negative cost must stay blank, got %q", got)
	}
	if got := FormatCost(0.01); got != "$0.01" {
		t.Fatalf("exactly one cent is a priced amount, got %q", got)
	}
	if got := FormatCost(0.004); got != "<$0.01" {
		t.Fatalf("a real but sub-cent cost must not read as free, got %q", got)
	}
	if got := FormatCost(1.234); got != "$1.23" {
		t.Fatalf("two decimals, got %q", got)
	}
	if got := FormatCost(12.999); got != "$13.00" {
		t.Fatalf("rounding must reach the printed cents, got %q", got)
	}
	/* A value just under a cent is the one the rounding decision turns on: a
	 * comparison written with <= would print "<$0.01" for exactly one cent too. */
	if got := FormatCost(0.009999); got != "<$0.01" {
		t.Fatalf("just under a cent stays under, got %q", got)
	}
}

// IsUncosted answers "was this request genuinely free, or did we just fail to
// price it". Getting the direction wrong either charges for a gap in the table
// or hides an unpriced request inside a total that looks complete.
func TestIsUncostedOnlyWhenPricingIsMissing(t *testing.T) {
	model := "claude-sonnet-4-5"
	if IsUncosted(0.02, &model, 1000) {
		t.Fatal("a priced request is not uncosted")
	}
	if IsUncosted(0, &model, 0) {
		t.Fatal("no tokens is not the same as no price")
	}
	if IsUncosted(0, nil, 1000) {
		t.Fatal("a missing model name is not a pricing gap")
	}
	known := "claude-sonnet-4-5"
	if IsUncosted(0, &known, 1000) {
		t.Fatalf("a known model with tokens must be priced: %v", EstimateCost(known, 1000))
	}
	unknown := "local/unknown:7"
	if !IsUncosted(0, &unknown, 1000) {
		t.Fatal("a model the table cannot price, with tokens spent, is uncosted")
	}
}
