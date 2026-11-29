package gateway

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Threshold rule refusal codes. They are stable.
const (
	RuleMissingParts   = "rule_missing_parts"
	RuleUnknownMetric  = "rule_unknown_metric"
	RuleBadLimit       = "rule_bad_limit"
	RuleBadMinRequests = "rule_bad_min_requests"
)

// RuleRefusal is the reason a threshold rule could not be parsed.
type RuleRefusal struct {
	Code string
}

func (e *RuleRefusal) Error() string { return e.Code + ": " + RuleFormat }

// RuleFormat is the one accepted shape, quoted in every refusal so a caller
// learns the grammar from the error instead of guessing.
const RuleFormat = "metric:above|below:limit[:min_requests]"

// ParseThreshold reads a rule from the CLI's compact form.
//
// The CLI takes one string rather than five flags because an operator writes a
// rule once and reads it many times; the compact form is the one that survives
// being pasted into a script. Everything about it is checked here so the
// command has no parsing left to do.
func ParseThreshold(raw string) (Threshold, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) < 3 || len(parts) > 4 {
		return Threshold{}, &RuleRefusal{Code: RuleMissingParts}
	}
	metric := strings.TrimSpace(parts[0])
	switch metric {
	case MetricErrorRate, MetricCompletionRate, MetricP95MS:
	default:
		return Threshold{}, &RuleRefusal{Code: RuleUnknownMetric}
	}
	direction := strings.TrimSpace(parts[1])
	if direction != "above" && direction != "below" {
		return Threshold{}, &RuleRefusal{Code: RuleMissingParts}
	}
	limit, err := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	if err != nil || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return Threshold{}, &RuleRefusal{Code: RuleBadLimit}
	}
	threshold := Threshold{Metric: metric, Above: direction == "above", Limit: limit}
	if len(parts) == 4 {
		minimum, err := strconv.Atoi(strings.TrimSpace(parts[3]))
		if err != nil || minimum < 0 {
			return Threshold{}, &RuleRefusal{Code: RuleBadMinRequests}
		}
		threshold.MinRequests = minimum
	}
	return threshold, nil
}

// RuleString renders the canonical compact form. An omitted minimum and an
// explicit zero both mean that no minimum applies.
func RuleString(t Threshold) string {
	direction := "below"
	if t.Above {
		direction = "above"
	}
	out := fmt.Sprintf("%s:%s:%s", t.Metric, direction, strconv.FormatFloat(t.Limit, 'f', -1, 64))
	if t.MinRequests > 0 {
		out += ":" + strconv.Itoa(t.MinRequests)
	}
	return out
}
