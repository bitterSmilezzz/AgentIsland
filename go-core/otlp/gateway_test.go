package otlp

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestGatewayMetricsCarryTheFourDimensions pins what is exported: counts and
// one latency percentile, each as its own gauge.
func TestGatewayMetricsCarryTheFourDimensions(t *testing.T) {
	p95 := int64(120)
	metrics := GatewaySnapshot{Requests: 10, Errors: 2, Interrupted: 1, P95MS: &p95}.Metrics("1700000000000000000")
	if len(metrics) != 4 {
		t.Fatalf("four gauges, got %d", len(metrics))
	}
	names := map[string]bool{}
	for _, raw := range metrics {
		metric := raw.(map[string]any)
		names[metric["name"].(string)] = true
	}
	for _, want := range []string{MetricGatewayRequests, MetricGatewayErrors, MetricGatewayInterrupted, MetricGatewayP95MS} {
		if !names[want] {
			t.Fatalf("missing %s in %v", want, names)
		}
	}
}

// TestUnmeasuredPercentileIsOmitted is the trap: a missing p95 must not travel
// as 0, because a zero latency reads as "fast" when it means "no data".
func TestUnmeasuredPercentileIsOmitted(t *testing.T) {
	metrics := GatewaySnapshot{Requests: 3, Errors: 0, Interrupted: 3}.Metrics("1")
	if len(metrics) != 3 {
		t.Fatalf("the percentile must be omitted, got %d gauges", len(metrics))
	}
	blob, err := json.Marshal(metrics)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), MetricGatewayP95MS) {
		t.Fatalf("an unmeasured percentile must not appear: %s", blob)
	}
}

// TestInterruptedIsNotFoldedIntoErrors keeps the two failure shapes apart: one
// finished wrong, the other never finished.
func TestInterruptedIsNotFoldedIntoErrors(t *testing.T) {
	metrics := GatewaySnapshot{Requests: 5, Errors: 1, Interrupted: 4}.Metrics("1")
	byName := map[string]float64{}
	for _, raw := range metrics {
		metric := raw.(map[string]any)
		points := metric["gauge"].(map[string]any)["dataPoints"].([]any)
		byName[metric["name"].(string)] = points[0].(map[string]any)["asDouble"].(float64)
	}
	if byName[MetricGatewayErrors] != 1 || byName[MetricGatewayInterrupted] != 4 {
		t.Fatalf("counts must stay separate: %v", byName)
	}
	if byName[MetricGatewayRequests] != 5 {
		t.Fatalf("requests must be the total: %v", byName)
	}
}

// TestGaugeTimestampIsNanoseconds keeps the OTLP unit right: the wire wants
// nanoseconds, and a millisecond value would land in 1970.
func TestGaugeTimestampIsNanoseconds(t *testing.T) {
	metrics := GatewaySnapshot{Requests: 1}.Metrics("1700000000000000000")
	point := metrics[0].(map[string]any)["gauge"].(map[string]any)["dataPoints"].([]any)[0].(map[string]any)
	if point["timeUnixNano"] != "1700000000000000000" {
		t.Fatalf("timestamp must be the given nanosecond string: %v", point["timeUnixNano"])
	}
	if len("1700000000000000000") != 19 {
		t.Fatal("this fixture is meant to be a 19-digit nanosecond value")
	}
}
