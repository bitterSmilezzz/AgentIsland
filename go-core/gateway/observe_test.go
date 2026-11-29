package gateway

import "testing"

// TestPercentileUsesNearestRank pins the definition an operator can reproduce:
// sort, then take the ceil(p/100 * n)-th value.
func TestPercentileUsesNearestRank(t *testing.T) {
	var o Observation
	for _, ms := range []int64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100} {
		o.Add("ok", ms, "")
	}
	if got, ok := o.Percentile(50); !ok || got != 50 {
		t.Fatalf("p50: %d %v", got, ok)
	}
	if got, ok := o.Percentile(95); !ok || got != 100 {
		t.Fatalf("p95: %d %v", got, ok)
	}
	if got, ok := o.Percentile(100); !ok || got != 100 {
		t.Fatalf("p100: %d %v", got, ok)
	}
	// A single value is its own every percentile.
	one := Observation{DurationsMS: []int64{7}}
	if got, ok := one.Percentile(95); !ok || got != 7 {
		t.Fatalf("single: %d %v", got, ok)
	}
}

// TestInterruptedRequestsStayOutOfThePercentile is the trap: a request the
// journal never saw finish has an unknown duration, so it must neither enter
// the sample set nor be counted as a zero.
func TestInterruptedRequestsStayOutOfThePercentile(t *testing.T) {
	var o Observation
	o.Add("ok", 100, "")
	o.Add("failed", 200, "http_500")
	o.Add("interrupted", 999_999, "")
	if len(o.DurationsMS) != 2 {
		t.Fatalf("an interrupted request has no duration to offer: %v", o.DurationsMS)
	}
	if got, _ := o.Percentile(50); got != 100 {
		t.Fatalf("the median must ignore the interrupted request: %d", got)
	}
	if o.Interrupted != 1 || o.Requests != 3 {
		t.Fatalf("the counts must stay separate: %+v", o)
	}
	// Completion rate counts it as unfinished.
	if rate, ok := o.CompletionRate(); !ok || rate < 0.66 || rate > 0.67 {
		t.Fatalf("completion rate: %v %v", rate, ok)
	}
}

// TestEmptyObservationIsNotHealthy pins "not measured" versus 0: no requests is
// an absence of data, not a perfect score.
func TestEmptyObservationIsNotHealthy(t *testing.T) {
	var o Observation
	if _, ok := o.ErrorRate(); ok {
		t.Fatal("an empty set has no error rate")
	}
	if _, ok := o.Percentile(95); ok {
		t.Fatal("an empty set has no percentile")
	}
	evaluation := Threshold{Metric: MetricErrorRate, Above: true, Limit: 0.5}.Evaluate(o)
	if evaluation.Fired || evaluation.Reason == "" {
		t.Fatalf("a rule with no data must stay quiet and say why: %+v", evaluation)
	}
}

// TestThresholdDirection pins above/below so a completion-rate rule does not
// fire backwards.
func TestThresholdDirection(t *testing.T) {
	var o Observation
	o.Add("ok", 10, "")
	o.Add("failed", 10, "http_500")
	o.Add("failed", 10, "http_500")
	// A failed request still produced a result, so a 4-request set has 3/4
	// completion; the interrupted one is what pulls it down.
	o.Add("interrupted", 0, "")
	errorRule := Threshold{Metric: MetricErrorRate, Above: true, Limit: 0.4}
	if evaluation := errorRule.Evaluate(o); !evaluation.Fired {
		t.Fatalf("50%% errors must exceed a 40%% limit: %+v", evaluation)
	}
	// Above:false is the "below the limit fires" direction; there is no second
	// field, so the direction cannot be set two ways at once.
	completionRule := Threshold{Metric: MetricCompletionRate, Above: false, Limit: 0.95}
	if evaluation := completionRule.Evaluate(o); !evaluation.Fired {
		t.Fatalf("a completion rate under the floor must fire: %+v", evaluation)
	}
	latencyRule := Threshold{Metric: MetricP95MS, Above: true, Limit: 5}
	if evaluation := latencyRule.Evaluate(o); !evaluation.Fired {
		t.Fatalf("p95 above the limit must fire: %+v", evaluation)
	}
	// The same numbers with the direction reversed must stay quiet.
	if evaluation := (Threshold{Metric: MetricErrorRate, Above: false, Limit: 0.4}).Evaluate(o); evaluation.Fired {
		t.Fatalf("an error rate under the limit must not fire: %+v", evaluation)
	}
}

// TestMinimumRequestsKeepsATinySampleQuiet pins the guard against alerting on
// one bad request out of one.
func TestMinimumRequestsKeepsATinySampleQuiet(t *testing.T) {
	var o Observation
	o.Add("failed", 10, "http_500")
	rule := Threshold{Metric: MetricErrorRate, Above: true, Limit: 0.5, MinRequests: 5}
	evaluation := rule.Evaluate(o)
	if evaluation.Fired {
		t.Fatalf("one of one must not fire: %+v", evaluation)
	}
	if evaluation.Reason == "" {
		t.Fatal("a suppressed rule must say why it stayed quiet")
	}
}

// TestAlertDedupRaisesOncePerWindow pins the dedup: the same window is reported
// once, and the next window is a new event.
func TestAlertDedupRaisesOncePerWindow(t *testing.T) {
	rule := Threshold{Metric: MetricErrorRate, Above: true, Limit: 0.2, WindowMS: 60_000}
	dedup := NewAlertDedup()
	window := int64(1_700_000_000_000)
	first := Alert{Key: AlertKey(rule, window), Metric: rule.Metric}
	if !dedup.Raise(first) {
		t.Fatal("the first raise must be reported")
	}
	if dedup.Raise(first) {
		t.Fatal("a repeat of the same window must stay quiet")
	}
	next := Alert{Key: AlertKey(rule, window+60_000), Metric: rule.Metric}
	if !dedup.Raise(next) {
		t.Fatal("the next window is a new event")
	}
	if dedup.Len() != 2 {
		t.Fatalf("remembered: %d", dedup.Len())
	}
	dedup.Forget(first.Key)
	if dedup.Len() != 1 {
		t.Fatalf("forget must release the key: %d", dedup.Len())
	}
}

// TestErrorClassesAreCounted keeps the failure breakdown usable for a console.
func TestErrorClassesAreCounted(t *testing.T) {
	var o Observation
	o.Add("failed", 10, "http_500")
	o.Add("failed", 10, "http_500")
	o.Add("failed", 10, "upstream_connection")
	o.Add("interrupted", 0, "")
	if o.ErrorClasses["http_500"] != 2 || o.ErrorClasses["upstream_connection"] != 1 {
		t.Fatalf("error classes: %+v", o.ErrorClasses)
	}
	if o.Failed != 3 {
		t.Fatalf("an interrupted request is not a failure class: %+v", o)
	}
}
