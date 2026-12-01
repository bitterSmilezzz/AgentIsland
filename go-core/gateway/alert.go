package gateway

import (
	"fmt"

	"agentisland.local/core/render"
)

// AlertEventKind maps a metric to an existing notification policy switch.
func AlertEventKind(metric string) render.EventKind {
	switch metric {
	case MetricErrorRate, MetricCompletionRate:
		return render.EventFailure
	case MetricInterruptedRate:
		return render.EventFailure
	case MetricP95MS:
		return render.EventCostSpike
	default:
		return ""
	}
}

// AlertMessage summarizes the observed value and the threshold.
func AlertMessage(alert Alert) string {
	return fmt.Sprintf("gateway %s: %.2f (limit %.2f)", alert.Metric, alert.Value, alert.Limit)
}
