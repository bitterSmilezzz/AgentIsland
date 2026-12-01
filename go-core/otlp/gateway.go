package otlp

// Gateway metric names. They follow the same "agentisland.<domain>.<metric>"
// shape as the four above, so a collector sees one naming scheme rather than
// two.
const (
	// MetricGatewayRequests is the number of requests in the sampled set.
	MetricGatewayRequests         = "agentisland.gateway.requests"
	MetricGatewayRecordedRequests = "agentisland.gateway.recorded_requests"
	MetricGatewayRecordedAttempts = "agentisland.gateway.recorded_attempts"
	MetricGatewayUnlinkedEntries  = "agentisland.gateway.unlinked_entries"
	// MetricGatewayErrors is the number that failed.
	MetricGatewayErrors = "agentisland.gateway.errors"
	// MetricGatewayInterrupted is the number that never produced a result. It
	// is separate from errors on purpose: a request that never finished is a
	// different problem from one that finished wrong.
	MetricGatewayInterrupted = "agentisland.gateway.interrupted"
	// MetricGatewayP95MS is the 95th percentile latency of completed requests.
	MetricGatewayP95MS = "agentisland.gateway.p95_ms"
)

// GatewaySnapshot is the gateway's contribution to one export.
//
// Percentiles and rates are carried as separate gauges rather than one
// "health" number: a collector can then alert on the dimension that matters
// without the gateway deciding which one that is. A metric the sample could not
// measure is omitted rather than sent as zero — a zero p95 reads as "fast",
// which is the opposite of "we had no data".
type GatewaySnapshot struct {
	Requests    int64
	Errors      int64
	Interrupted int64
	// P95MS is present only when at least one completed request was timed.
	P95MS         *int64
	RequestCounts *GatewayRequestCounts
}

// GatewayRequestCounts holds the ledger request and attempt reconciliation.
type GatewayRequestCounts struct {
	RecordedRequests int64
	RecordedAttempts int64
	UnlinkedEntries  int64
}

// Metrics renders the gateway gauges for an export payload.
func (g GatewaySnapshot) Metrics(nanos string) []any {
	metrics := []any{
		gatewayGauge(MetricGatewayRequests, "1", g.Requests, nanos),
		gatewayGauge(MetricGatewayErrors, "1", g.Errors, nanos),
		gatewayGauge(MetricGatewayInterrupted, "1", g.Interrupted, nanos),
	}
	if counts := g.RequestCounts; counts != nil {
		metrics = append(metrics,
			gatewayGauge(MetricGatewayRecordedRequests, "1", counts.RecordedRequests, nanos),
			gatewayGauge(MetricGatewayRecordedAttempts, "1", counts.RecordedAttempts, nanos),
			gatewayGauge(MetricGatewayUnlinkedEntries, "1", counts.UnlinkedEntries, nanos),
		)
	}
	if g.P95MS != nil {
		metrics = append(metrics, gatewayGauge(MetricGatewayP95MS, "ms", *g.P95MS, nanos))
	}
	return metrics
}

// gatewayGauge renders one point. The value is converted to float64 because the
// OTLP field the point lands in is asDouble: sending an integer there is
// accepted by JSON but leaves the type to the receiver's guess.
func gatewayGauge(name, unit string, value any, nanos string) map[string]any {
	number := 0.0
	switch v := value.(type) {
	case int64:
		number = float64(v)
	case int:
		number = float64(v)
	case float64:
		number = v
	}
	return map[string]any{
		"name": name, "unit": unit,
		"gauge": map[string]any{"dataPoints": []any{map[string]any{
			"asDouble": number, "timeUnixNano": nanos,
		}}},
	}
}
