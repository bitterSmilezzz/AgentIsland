package cost

import (
	"fmt"
	"math"
	"strings"
)

type Rate struct {
	InputPerMillion  float64
	OutputPerMillion float64
}

func (r Rate) BlendedPerToken() float64 {
	return ((r.InputPerMillion*3.0 + r.OutputPerMillion) / 4.0) / 1_000_000.0
}

// KnownRates order is semantic: rateFor returns the first match, so more
// specific patterns must stay before broader ones.
var KnownRates = []struct {
	Pattern string
	Rate    Rate
}{
	{Pattern: "claude-3-7-sonnet", Rate: Rate{InputPerMillion: 3.0, OutputPerMillion: 15.0}},
	{Pattern: "claude-3-5-sonnet", Rate: Rate{InputPerMillion: 3.0, OutputPerMillion: 15.0}},
	{Pattern: "claude-3-5-haiku", Rate: Rate{InputPerMillion: 0.8, OutputPerMillion: 4.0}},
	{Pattern: "claude-3-haiku", Rate: Rate{InputPerMillion: 0.25, OutputPerMillion: 1.25}},
	{Pattern: "claude-3-opus", Rate: Rate{InputPerMillion: 15.0, OutputPerMillion: 75.0}},
	{Pattern: "claude-opus", Rate: Rate{InputPerMillion: 15.0, OutputPerMillion: 75.0}},
	{Pattern: "claude-sonnet", Rate: Rate{InputPerMillion: 3.0, OutputPerMillion: 15.0}},
	{Pattern: "claude-haiku", Rate: Rate{InputPerMillion: 0.8, OutputPerMillion: 4.0}},
	{Pattern: "gpt-4o-mini", Rate: Rate{InputPerMillion: 0.15, OutputPerMillion: 0.6}},
	{Pattern: "gpt-4o", Rate: Rate{InputPerMillion: 2.5, OutputPerMillion: 10.0}},
	{Pattern: "gpt-4-turbo", Rate: Rate{InputPerMillion: 10.0, OutputPerMillion: 30.0}},
	{Pattern: "gpt-4", Rate: Rate{InputPerMillion: 30.0, OutputPerMillion: 60.0}},
	{Pattern: "gpt-3.5-turbo", Rate: Rate{InputPerMillion: 0.5, OutputPerMillion: 1.5}},
	{Pattern: "o1-mini", Rate: Rate{InputPerMillion: 1.1, OutputPerMillion: 4.4}},
	{Pattern: "o1-preview", Rate: Rate{InputPerMillion: 15.0, OutputPerMillion: 60.0}},
	{Pattern: "o1", Rate: Rate{InputPerMillion: 15.0, OutputPerMillion: 60.0}},
	{Pattern: "o3-mini", Rate: Rate{InputPerMillion: 1.1, OutputPerMillion: 4.4}},
	{Pattern: "o3", Rate: Rate{InputPerMillion: 2.5, OutputPerMillion: 10.0}},
	{Pattern: "deepseek-reasoner", Rate: Rate{InputPerMillion: 0.55, OutputPerMillion: 2.19}},
	{Pattern: "deepseek-r1", Rate: Rate{InputPerMillion: 0.55, OutputPerMillion: 2.19}},
	{Pattern: "deepseek-chat", Rate: Rate{InputPerMillion: 0.14, OutputPerMillion: 0.28}},
	{Pattern: "deepseek-v3", Rate: Rate{InputPerMillion: 0.14, OutputPerMillion: 0.28}},
	{Pattern: "deepseek", Rate: Rate{InputPerMillion: 0.14, OutputPerMillion: 0.28}},
	{Pattern: "gemini-2.0-flash", Rate: Rate{InputPerMillion: 0.1, OutputPerMillion: 0.4}},
	{Pattern: "gemini-2.5-flash", Rate: Rate{InputPerMillion: 0.1, OutputPerMillion: 0.4}},
	{Pattern: "gemini-1.5-flash", Rate: Rate{InputPerMillion: 0.075, OutputPerMillion: 0.3}},
	{Pattern: "gemini-2.0-pro", Rate: Rate{InputPerMillion: 1.25, OutputPerMillion: 5.0}},
	{Pattern: "gemini-2.5-pro", Rate: Rate{InputPerMillion: 1.25, OutputPerMillion: 5.0}},
	{Pattern: "gemini-1.5-pro", Rate: Rate{InputPerMillion: 1.25, OutputPerMillion: 5.0}},
	{Pattern: "gemini-flash", Rate: Rate{InputPerMillion: 0.1, OutputPerMillion: 0.4}},
	{Pattern: "gemini-pro", Rate: Rate{InputPerMillion: 1.25, OutputPerMillion: 5.0}},
	{Pattern: "qwen-max", Rate: Rate{InputPerMillion: 2.4, OutputPerMillion: 9.6}},
	{Pattern: "qwen-plus", Rate: Rate{InputPerMillion: 0.4, OutputPerMillion: 1.2}},
	{Pattern: "qwen-turbo", Rate: Rate{InputPerMillion: 0.1, OutputPerMillion: 0.2}},
	{Pattern: "codestral", Rate: Rate{InputPerMillion: 0.3, OutputPerMillion: 0.9}},
	{Pattern: "mistral-large", Rate: Rate{InputPerMillion: 2.0, OutputPerMillion: 6.0}},
	{Pattern: "mistral-small", Rate: Rate{InputPerMillion: 0.2, OutputPerMillion: 0.6}},
}

// RateFor trims and lowercases the model id, then returns the first table match.
func RateFor(model string) (Rate, bool) {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return Rate{}, false
	}
	for _, entry := range KnownRates {
		if lower == entry.Pattern || strings.Contains(lower, entry.Pattern) {
			return entry.Rate, true
		}
	}
	return Rate{}, false
}

func EstimateCost(model string, tokens int64) *float64 {
	if tokens <= 0 {
		return nil
	}
	rate, ok := RateFor(model)
	if !ok {
		return nil
	}
	value := float64(tokens) * rate.BlendedPerToken()
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

const UncostedText = "未计价"

// ResolveCost prefers recorded cost, then a blended estimate, then no number.
func ResolveCost(actual float64, modelID *string, tokens *int64) (float64, string, bool) {
	if actual > 0 {
		return actual, FormatCost(actual), false
	}
	if modelID != nil && tokens != nil {
		if estimate := EstimateCost(*modelID, *tokens); estimate != nil {
			return *estimate, FormatEstimate(*estimate), true
		}
	}
	return 0, "", false
}

// IsUncosted reports usage with no rate: unknown, not free.
func IsUncosted(actual float64, modelID *string, tokens int64) bool {
	if actual > 0 || tokens <= 0 || modelID == nil {
		return false
	}
	return EstimateCost(*modelID, tokens) == nil
}

// FormatCost matches the Rust display: <=0 empty, under a cent <$0.01.
func FormatCost(value float64) string {
	if value <= 0 {
		return ""
	}
	if value < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", value)
}

func FormatEstimate(value float64) string {
	if value <= 0 {
		return ""
	}
	if value < 0.01 {
		return "~<$0.01"
	}
	return fmt.Sprintf("~$%.2f", value)
}
