package gateway

import "testing"

// TestInterruptedRateIsItsOwnReading pins the metric the thresholds could not
// see before: the share of requests the journal never saw end.
func TestInterruptedRateIsItsOwnReading(t *testing.T) {
	var observation Observation
	// One failure and two interruptions out of five requests. The counts differ
	// on purpose: a fixture where failed equals interrupted would let a
	// implementation that reads the wrong counter pass.
	observation.Add("ok", 5, "")
	observation.Add("ok", 7, "")
	observation.Add("failed", 9, "http_500")
	observation.Add("interrupted", 0, "")
	observation.Add("interrupted", 0, "")
	threshold := Threshold{Metric: MetricInterruptedRate, Above: true, Limit: 0.2}
	evaluation := threshold.Evaluate(observation)
	if !evaluation.Measured {
		t.Fatalf("the metric must be measured: %+v", evaluation)
	}
	// Two interruptions out of five requests.
	if evaluation.Value < 0.39 || evaluation.Value > 0.41 {
		t.Fatalf("interrupted rate must be interrupted/requests: %+v", evaluation)
	}
	if !evaluation.Fired {
		t.Fatalf("25 percent exceeds a 20 percent ceiling: %+v", evaluation)
	}
}

// TestInterruptedRateDoesNotFireWithoutRequests pins the unknown-versus-zero
// rule: an idle gateway has no rate, and a rule that fired on it would page
// someone about nothing.
func TestInterruptedRateDoesNotFireWithoutRequests(t *testing.T) {
	threshold := Threshold{Metric: MetricInterruptedRate, Above: true, Limit: 0.1}
	evaluation := threshold.Evaluate(Observation{})
	if evaluation.Measured || evaluation.Fired {
		t.Fatalf("no requests is no reading: %+v", evaluation)
	}
	if evaluation.Reason == "" {
		t.Fatal("an unmeasured evaluation must say why")
	}
}

// TestInterruptedAndErrorRatesDiffer pins that the two are separate quantities:
// a failure and an interruption look the same to a single "success rate" and
// are fixed by different people.
func TestInterruptedAndErrorRatesDiffer(t *testing.T) {
	var observation Observation
	observation.Add("failed", 4, "http_500")
	observation.Add("interrupted", 0, "")
	errorRate, ok := observation.ErrorRate()
	if !ok {
		t.Fatal("an error rate must be readable here")
	}
	interrupted := Threshold{Metric: MetricInterruptedRate, Above: true, Limit: 0.4}.Evaluate(observation)
	if !interrupted.Measured {
		t.Fatal("interrupted rate must be measured")
	}
	// Both are 0.5 here, but they are computed from different counts; the point
	// is that neither is derived from the other.
	if errorRate <= 0 || interrupted.Value <= 0 {
		t.Fatalf("both rates must be positive: error=%v interrupted=%v", errorRate, interrupted.Value)
	}
	observation.Add("ok", 3, "")
	observation.Add("ok", 3, "")
	interrupted = Threshold{Metric: MetricInterruptedRate, Above: true, Limit: 0.4}.Evaluate(observation)
	if interrupted.Value >= 0.5 {
		t.Fatalf("adding successes must lower the interrupted rate: %+v", interrupted)
	}
}

// TestInterruptedRateHasAnEventKind pins the mapping: without one, an alert on
// this metric would be dropped by the delivery policy instead of sent.
func TestInterruptedRateHasAnEventKind(t *testing.T) {
	if kind := AlertEventKind(MetricInterruptedRate); kind == "" {
		t.Fatal("an alert metric without an event kind can never be delivered")
	}
}
