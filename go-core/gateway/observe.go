package gateway

import (
	"fmt"
	"sort"
)

// Observation is the aggregation of one set of requests: how long they took,
// which of them failed, and which of them never produced a result at all.
//
// The three outcomes are kept apart on purpose. A request that finished slowly
// and one that never finished are different problems, and a latency percentile
// that quietly counts "never finished" as "fast" is worse than no percentile.
type Observation struct {
	Requests    int
	OK          int
	Failed      int
	Interrupted int
	// DurationsMS holds only the requests that actually produced a result.
	DurationsMS []int64
	// ErrorClasses counts failures by their recorded class.
	ErrorClasses map[string]int
}

// Add folds one request into the observation. An interrupted request has no
// duration: the journal never saw it end, so its elapsed time is unknown rather
// than zero.
func (o *Observation) Add(status string, durationMS int64, errorClass string) {
	o.Requests++
	switch status {
	case "ok":
		o.OK++
		o.DurationsMS = append(o.DurationsMS, nonNegative(durationMS))
	case "failed":
		o.Failed++
		o.DurationsMS = append(o.DurationsMS, nonNegative(durationMS))
		if errorClass != "" {
			if o.ErrorClasses == nil {
				o.ErrorClasses = map[string]int{}
			}
			o.ErrorClasses[errorClass]++
		}
	case "interrupted":
		o.Interrupted++
	default:
		// An unknown status is still a request; it just cannot be classified.
		// Counting it keeps the total honest without pretending to know what it
		// was.
		o.Failed++
	}
}

// AddServed folds in a request that was answered without an upstream call.
//
// A cache hit is a served request: the caller got a real answer, so it belongs
// in the request count and in the completion rate. It has no latency to report
// — the journal stores 0 for it because nothing was measured, not because it
// was instant — so it must not enter the duration sample. Two cached answers
// among two slow requests would otherwise report a median of zero, which is the
// same mistake as counting an interrupted request as fast.
func (o *Observation) AddServed(status string) {
	o.Requests++
	switch status {
	case "ok":
		o.OK++
	case "interrupted":
		o.Interrupted++
	default:
		o.Failed++
	}
}

func nonNegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// ErrorRate is failures over all requests. A set with no requests reports
// "not measured" rather than 0: zero failures out of zero requests is not a
// healthy service, it is an absence of data.
func (o Observation) ErrorRate() (float64, bool) {
	if o.Requests == 0 {
		return 0, false
	}
	return float64(o.Failed) / float64(o.Requests), true
}

// CompletionRate is requests that produced any result over all requests.
func (o Observation) CompletionRate() (float64, bool) {
	if o.Requests == 0 {
		return 0, false
	}
	return float64(o.Requests-o.Interrupted) / float64(o.Requests), true
}

// Quantile is one percentile reading.
type Quantile struct {
	Percentile float64
	ValueMS    int64
}

// Percentile reports the p-th percentile of the recorded durations using the
// nearest-rank method, which is the definition an operator can reproduce by
// hand: sort the values, take the ceil(p/100 * n)-th one.
//
// Two choices are pinned. Requests with no result are excluded from the sample
// set, so a stuck request cannot make the median look fast. With an empty
// sample set the answer is "not measured" rather than 0.
func (o Observation) Percentile(p float64) (int64, bool) {
	if len(o.DurationsMS) == 0 {
		return 0, false
	}
	values := make([]int64, len(o.DurationsMS))
	copy(values, o.DurationsMS)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	rank := int(float64(len(values))*p/100.0 + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(values) {
		rank = len(values)
	}
	return values[rank-1], true
}

// Percentiles reports the percentiles an operator asks for, in one pass.
func (o Observation) Percentiles(points ...float64) []Quantile {
	out := make([]Quantile, 0, len(points))
	for _, p := range points {
		if value, ok := o.Percentile(p); ok {
			out = append(out, Quantile{Percentile: p, ValueMS: value})
		}
	}
	return out
}

// Threshold is one alert rule: a metric compared against a limit over a window.
type Threshold struct {
	// Metric is "error_rate", "completion_rate" or "p95_ms".
	Metric string
	// Above fails when the value is greater; Below when it is smaller.
	Above bool
	Limit float64
	// WindowMS bounds the aggregation window this rule looks at.
	WindowMS int64
	// MinRequests keeps a rule from firing on a sample too small to mean
	// anything. A single failure out of one request is a 100% error rate and
	// still not evidence.
	MinRequests int
}

// The metric names a threshold may use.
const (
	MetricErrorRate      = "error_rate"
	MetricCompletionRate = "completion_rate"
	MetricP95MS          = "p95_ms"
	// MetricInterruptedRate is the share of requests the journal never saw end.
	// It is not the error rate: an interrupted request did not fail, it simply
	// never produced a result, and an operator fixes the two differently (one is
	// the upstream, the other is a hang or a lost process).
	MetricInterruptedRate = "interrupted_rate"
)

// Evaluation is one threshold's verdict.
type Evaluation struct {
	Metric   string
	Value    float64
	Measured bool
	Limit    float64
	Fired    bool
	// Reason says why an otherwise-firing rule stayed quiet, so a silent
	// alert is explainable.
	Reason string
}

// Evaluate checks one threshold against an observation.
func (t Threshold) Evaluate(o Observation) Evaluation {
	evaluation := Evaluation{Metric: t.Metric, Limit: t.Limit}
	if t.MinRequests > 0 && o.Requests < t.MinRequests {
		evaluation.Reason = fmt.Sprintf("only %d requests, need %d", o.Requests, t.MinRequests)
		return evaluation
	}
	switch t.Metric {
	case MetricErrorRate:
		rate, ok := o.ErrorRate()
		if !ok {
			evaluation.Reason = "no requests"
			return evaluation
		}
		evaluation.Value = rate
	case MetricCompletionRate:
		rate, ok := o.CompletionRate()
		if !ok {
			evaluation.Reason = "no requests"
			return evaluation
		}
		evaluation.Value = rate
	case MetricP95MS:
		value, ok := o.Percentile(95)
		if !ok {
			evaluation.Reason = "no completed requests"
			return evaluation
		}
		evaluation.Value = float64(value)
	case MetricInterruptedRate:
		if o.Requests == 0 {
			// No requests is not a zero rate: it is no reading at all, and a rule
			// that fired on it would page someone about an idle gateway.
			evaluation.Reason = "no requests"
			return evaluation
		}
		evaluation.Value = float64(o.Interrupted) / float64(o.Requests)
	default:
		evaluation.Reason = "unknown metric " + t.Metric
		return evaluation
	}
	evaluation.Measured = true
	if t.Above {
		evaluation.Fired = evaluation.Value > t.Limit
	} else {
		evaluation.Fired = evaluation.Value < t.Limit
	}
	return evaluation
}

// Alert is one fired threshold, keyed so the same condition is not reported
// twice for the same window.
type Alert struct {
	Key    string
	Metric string
	Value  float64
	Limit  float64
}

// AlertKey identifies the rule and its window.
func AlertKey(threshold Threshold, windowStartMS int64) string {
	return fmt.Sprintf("%s|%d|%d", RuleString(threshold), threshold.WindowMS, windowStartMS)
}

// AlertDedup keeps the alerts already raised so a repeated scan of the same
// window stays quiet. It only remembers keys, never request content.
type AlertDedup struct {
	seen map[string]bool
}

// NewAlertDedup returns an empty dedup set.
func NewAlertDedup() *AlertDedup {
	return &AlertDedup{seen: map[string]bool{}}
}

// Raise records an alert and reports whether it is new. The first raise of a
// key is new; a repeat is not. Silence is reserved for repeats, never for a
// first occurrence.
func (d *AlertDedup) Raise(alert Alert) bool {
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.seen[alert.Key] {
		return false
	}
	d.seen[alert.Key] = true
	return true
}

// Forget releases a key so a later window starting at the same instant can
// raise again. It exists so the set does not grow without bound across long
// runs.
func (d *AlertDedup) Forget(key string) {
	delete(d.seen, key)
}

// Len reports how many keys are remembered.
func (d *AlertDedup) Len() int { return len(d.seen) }
