package gateway

import (
	"strings"
	"testing"
)

// TestParseThresholdRoundTrips pins the grammar: one compact string, parsed
// then rendered back, so a script can echo exactly what it meant.
func TestParseThresholdRoundTrips(t *testing.T) {
	cases := []string{
		"error_rate:above:0.5",
		"completion_rate:below:0.95",
		"p95_ms:above:1200",
		"error_rate:above:0.5:5",
	}
	for _, raw := range cases {
		threshold, err := ParseThreshold(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if got := RuleString(threshold); got != raw {
			t.Fatalf("%q round-tripped to %q", raw, got)
		}
	}
	zero, err := ParseThreshold("error_rate:above:0.5:0")
	if err != nil || RuleString(zero) != "error_rate:above:0.5" {
		t.Fatalf("explicit zero minimum should canonicalize to an omitted minimum: %+v, %v", zero, err)
	}
	if threshold, _ := ParseThreshold("error_rate:above:0.5:5"); threshold.MinRequests != 5 || !threshold.Above {
		t.Fatalf("direction and minimum must survive: %+v", threshold)
	}
}

// TestParseThresholdRefusals pins each refusal, so a caller learns the grammar
// from the error rather than from a guess.
func TestParseThresholdRefusals(t *testing.T) {
	cases := map[string]string{
		"":                       RuleMissingParts,
		"error_rate":             RuleMissingParts,
		"error_rate:above":       RuleMissingParts,
		"bogus:above:1":          RuleUnknownMetric,
		"error_rate:sideways:1":  RuleMissingParts,
		"error_rate:above:abc":   RuleBadLimit,
		"error_rate:above:NaN":   RuleBadLimit,
		"error_rate:above:+Inf":  RuleBadLimit,
		"p95_ms:below:-Inf":      RuleBadLimit,
		"error_rate:above:1:x":   RuleBadMinRequests,
		"error_rate:above:1:-1":  RuleBadMinRequests,
		"error_rate:above:1:2:3": RuleMissingParts,
	}
	for raw, want := range cases {
		_, err := ParseThreshold(raw)
		refusal, ok := err.(*RuleRefusal)
		if !ok || refusal.Code != want {
			t.Fatalf("%q: want %q, got %v", raw, want, err)
		}
		// Every refusal quotes the accepted shape.
		if err.Error() == "" || !strings.Contains(err.Error(), RuleFormat) {
			t.Fatalf("%q: the refusal must quote the grammar: %v", raw, err)
		}
	}
}
