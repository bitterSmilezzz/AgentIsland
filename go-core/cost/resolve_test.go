package cost

import (
	"strings"
	"testing"
)

// The report shows three different things through one function: a recorded
// cost, a labelled estimate, and nothing at all. Which one comes out decides
// whether a user reads a number as "this is what I was billed" or "this is a
// guess". Nothing executed this function before: report.go calls it three
// times and only IsUncosted had tests.
func TestResolveCostPrefersRecordedRequiresLabelOnEstimateAndStaysSilent(t *testing.T) {
	model, tokens := "claude-sonnet-4", int64(1000)

	// A recorded cost wins even when the model is unknown: the number came from
	// the bill, so an absent rate table cannot override it.
	unknownModel := "not-a-model"
	got, text, estimated := ResolveCost(1.234, &unknownModel, &tokens)
	if got != 1.234 || estimated || text != FormatCost(1.234) {
		t.Fatalf("a recorded cost must be returned as recorded: %v %q estimated=%v", got, text, estimated)
	}

	// With no recorded cost the estimate is only allowed out with a marker, so
	// the interface can never present it as billed.
	got, text, estimated = ResolveCost(0, &model, &tokens)
	if !estimated {
		t.Fatal("an estimated cost must be labelled as one")
	}
	if text != FormatEstimate(got) || text[0] != '~' {
		t.Fatalf("an estimate is shown with a ~ prefix, got %q for %v", text, got)
	}
	if got <= 0 {
		t.Fatalf("a known model with tokens must produce a positive estimate, got %v", got)
	}

	// Missing inputs are not zero: a nil model, a nil token count, and a non-
	// positive count each leave the report saying nothing rather than "$0.00".
	for _, missing := range []struct {
		name   string
		model  *string
		tokens *int64
	}{
		{"no model", nil, &tokens},
		{"no token count", &model, nil},
		{"zero tokens", &model, ptrInt64(0)},
		{"negative tokens", &model, ptrInt64(-5)},
	} {
		got, text, estimated := ResolveCost(0, missing.model, missing.tokens)
		// The number can legitimately be 0; what must never appear is a currency
		// symbol, because that is the sentence the user reads.
		if got != 0 || text != "" || estimated || strings.Contains(text, "$") {
			t.Fatalf("%s: got %v %q estimated=%v, want silence with no currency symbol", missing.name, got, text, estimated)
		}
	}

	// An unpriced model is silence too, not a zero-cost estimate.
	if got, text, estimated := ResolveCost(0, &unknownModel, &tokens); got != 0 || text != "" || estimated {
		t.Fatalf("an unpriced model must stay silent: %v %q estimated=%v", got, text, estimated)
	}

	// The recorded path is the only one whose text has no ~ marker, and this is
	// the sentence the user reads, so it is asserted explicitly.
	if FormatEstimate(0.02) != "~$0.02" || FormatCost(0.02) != "$0.02" {
		t.Fatalf("estimate and recorded text must stay distinguishable: %q vs %q", FormatEstimate(0.02), FormatCost(0.02))
	}
	if FormatEstimate(0.001) != "~<$0.01" || FormatCost(0.001) != "<$0.01" {
		t.Fatalf("sub-cent text must keep the marker too: %q vs %q", FormatEstimate(0.001), FormatCost(0.001))
	}
	if FormatEstimate(0) != "" || FormatEstimate(-1) != "" {
		t.Fatalf("a non-positive estimate must render empty, got %q %q", FormatEstimate(0), FormatEstimate(-1))
	}
}

func ptrInt64(value int64) *int64 { return &value }
