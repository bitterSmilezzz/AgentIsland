package gateway

import (
	"strings"
	"testing"

	"agentisland.local/core/render"
)

// TestAlertEventKindReusesExistingKinds pins that gateway alerts ride the
// notifier's existing switches rather than inventing new ones.
func TestAlertEventKindReusesExistingKinds(t *testing.T) {
	cases := map[string]render.EventKind{
		MetricErrorRate:      render.EventFailure,
		MetricCompletionRate: render.EventFailure,
		MetricP95MS:          render.EventCostSpike,
	}
	for metric, want := range cases {
		if got := AlertEventKind(metric); got != want {
			t.Fatalf("%s: got %q want %q", metric, got, want)
		}
	}
}

// TestUnknownMetricHasNoCarrier keeps an unclassifiable alert from being sent
// under the wrong switch: an empty answer means "do not notify".
func TestUnknownMetricHasNoCarrier(t *testing.T) {
	for _, metric := range []string{"", "bogus_metric", "requests"} {
		if got := AlertEventKind(metric); got != "" {
			t.Fatalf("%q must have no carrier, got %q", metric, got)
		}
	}
}

// TestAlertMessageNamesValueAndLimit keeps the text useful: it must say what
// fired, at what value, against what limit.
func TestAlertMessageNamesValueAndLimit(t *testing.T) {
	message := AlertMessage(Alert{Metric: MetricErrorRate, Value: 0.75, Limit: 0.5})
	for _, want := range []string{MetricErrorRate, "0.75", "0.50"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message must carry %q: %s", want, message)
		}
	}
	// A whole number still renders two decimals, so a reader can compare values
	// without normalising them first.
	latency := AlertMessage(Alert{Metric: MetricP95MS, Value: 120, Limit: 100})
	if !strings.Contains(latency, "120.00") || !strings.Contains(latency, "100.00") {
		t.Fatalf("latency message: %s", latency)
	}
}

func TestAlertMessageFormatsNegativeAndLargeValues(t *testing.T) {
	got := AlertMessage(Alert{Metric: MetricP95MS, Value: 1e18, Limit: -0.125})
	if got != "gateway p95_ms: 1000000000000000000.00 (limit -0.12)" {
		t.Fatalf("unexpected message: %s", got)
	}
}

func TestAlertKeyDistinguishesRules(t *testing.T) {
	rule := Threshold{Metric: MetricErrorRate, Above: true, Limit: 0.50001, WindowMS: 60_000}
	key := AlertKey(rule, 0)
	for _, changed := range []Threshold{
		{Metric: rule.Metric, Above: false, Limit: rule.Limit, WindowMS: rule.WindowMS},
		{Metric: rule.Metric, Above: true, Limit: 0.50002, WindowMS: rule.WindowMS},
		{Metric: rule.Metric, Above: true, Limit: rule.Limit, WindowMS: rule.WindowMS, MinRequests: 2},
		{Metric: rule.Metric, Above: true, Limit: rule.Limit, WindowMS: 30_000},
	} {
		if got := AlertKey(changed, 0); got == key {
			t.Fatalf("distinct rule shares dedup key %q: %+v", got, changed)
		}
	}
}
