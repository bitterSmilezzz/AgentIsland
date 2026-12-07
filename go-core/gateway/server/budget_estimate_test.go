package server

import (
	"testing"
)

// maxOutputOf reads the declared output ceiling from each protocol's own field.
// A missed field is not cosmetic: the claim then falls back to one token and a
// budget that could afford the request is exhausted by the next one instead.
func TestMaxOutputReadsEveryProtocolsCeiling(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"chat max_tokens", `{"max_tokens":512}`, 512},
		{"responses max_output_tokens", `{"max_output_tokens":256}`, 256},
		{"gemini generationConfig", `{"generationConfig":{"maxOutputTokens":128}}`, 128},
		{"responses wins over chat field", `{"max_tokens":10,"max_output_tokens":99}`, 99},
		{"gemini wins over chat field", `{"max_tokens":10,"generationConfig":{"maxOutputTokens":77}}`, 77},
		{"none declared", `{"messages":[]}`, 0},
		{"not json", `nope`, 0},
		{"null body", `null`, 0},
		{"negative ceiling", `{"max_tokens":-5}`, -5},
	}
	for _, tc := range cases {
		if got := maxOutputOf([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, got, tc.want)
		}
	}
}

// The claim is a lower bound on what the request will consume. A declared
// ceiling of 8 means it will be billed at least 8 output tokens; no declaration
// claims the smallest unit that still closes the window. Claiming more (an
// upper bound) would let the estimate alone exhaust a small budget — that was
// the first attempt and it refused the very first request.
func TestBudgetEstimateIsALowerBound(t *testing.T) {
	cases := []struct {
		name      string
		bodyBytes int
		maxOutput int
		want      uint64
	}{
		{"declared ceiling", 1000, 8, 8},
		{"large declared ceiling", 10, 4000, 4000},
		{"no declaration claims one unit", 10, 0, 1},
		{"negative declaration claims one unit", 10, -1, 1},
	}
	for _, tc := range cases {
		if got := budgetEstimate(tc.bodyBytes, tc.maxOutput); got != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, got, tc.want)
		}
	}
	// The body size must not inflate the claim: the gateway cannot price input
	// before the upstream answers, and inventing a price there is what refused
	// affordable work.
	if small, large := budgetEstimate(10, 8), budgetEstimate(1_000_000, 8); small != large {
		t.Fatalf("body size must not change the claim: %d vs %d", small, large)
	}
}

// An unreadable body must not reject the request: the ceiling simply is not
// declared, so the claim stays at the floor.
func TestBudgetEstimateSurvivesAnUnreadableBody(t *testing.T) {
	if got := budgetEstimate(3, maxOutputOf([]byte("not json"))); got != 1 {
		t.Fatalf("an unreadable body must claim the floor, got %d", got)
	}
}
