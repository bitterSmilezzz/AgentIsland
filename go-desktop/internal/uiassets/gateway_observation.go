package uiassets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// GatewayObservation is the desktop's read-only view of what the gateway
// journal says about latency, failures and error classes.
//
// It uses the same arithmetic the CLI's "gateway stats" prints
// (gateway.Observation and gateway.Sliding), not a second implementation: a page
// that averaged differently from the command would make two readers disagree
// about the same ledger.
//
// Measured is the honesty switch. False means there were no samples to compute a
// rate from -- not that the service was healthy. The rates stay nil in that case
// so nobody can render "0% errors" for "nothing was measured".
type GatewayObservation struct {
	Configured bool   `json:"configured"`
	Dir        string `json:"dir"`
	Reason     string `json:"reason"`
	// Requests counts served requests, cache hits included; a cache hit never
	// contributes a latency sample because its recorded 0 means "not measured".
	Requests       int                     `json:"requests"`
	OK             int                     `json:"ok"`
	Failed         int                     `json:"failed"`
	Interrupted    int                     `json:"interrupted"`
	Measured       bool                    `json:"measured"`
	ErrorRate      *float64                `json:"error_rate,omitempty"`
	CompletionRate *float64                `json:"completion_rate,omitempty"`
	Percentiles    []ObservationPercentile `json:"percentiles"`
	ErrorClasses   []ObservationErrorClass `json:"error_classes"`
	Windows        []ObservationWindow     `json:"windows"`
}

type ObservationPercentile struct {
	Percentile float64 `json:"percentile"`
	ValueMS    int64   `json:"value_ms"`
}

type ObservationErrorClass struct {
	Class string `json:"class"`
	Count int    `json:"count"`
}

type ObservationWindow struct {
	StartMS     int64                   `json:"start_ms"`
	Requests    int                     `json:"requests"`
	Failed      int                     `json:"failed"`
	Interrupted int                     `json:"interrupted"`
	Percentiles []ObservationPercentile `json:"percentiles"`
}

// ReadGatewayObservation reads the journal and reports what it measured.
//
// windowMS buckets the last four windows the CLI also reports; 0 keeps the single
// aggregate. Reading is read-only: it never creates the ledger directory and
// never rewrites a journal it does not understand.
func ReadGatewayObservation(dir string, windowMS int64) GatewayObservation {
	view := GatewayObservation{Dir: dir, Percentiles: []ObservationPercentile{}, ErrorClasses: []ObservationErrorClass{}, Windows: []ObservationWindow{}}
	if dir == "" {
		return view
	}
	view.Configured = true
	if !filepath.IsAbs(dir) {
		view.Reason = "请设置网关状态目录的绝对路径。"
		return view
	}
	journal := filepath.Join(dir, "ledger")
	if _, err := os.Stat(journal); errors.Is(err, fs.ErrNotExist) {
		view.Reason = "状态目录下没有账本。"
		return view
	}
	entries, err := ledger.ReadEntries(journal)
	if err != nil {
		view.Reason = "账本读取失败，请检查目录权限与账本格式。"
		return view
	}
	var observation gateway.Observation
	var sliding *gateway.Sliding
	if windowMS > 0 {
		nowMS := int64(0)
		for _, entry := range entries {
			if entry.AtMS > nowMS {
				nowMS = entry.AtMS
			}
		}
		sliding, _ = gateway.NewSliding(windowMS, nowMS, 4)
	}
	for _, entry := range entries {
		if gateway.IsCacheHit(entry.Upstream) {
			observation.AddServed(string(entry.Status))
			if sliding != nil {
				sliding.AddServed(entry.AtMS, string(entry.Status))
			}
			continue
		}
		observation.Add(string(entry.Status), entry.DurationMS, entry.ErrorClass)
		if sliding != nil {
			sliding.Add(entry.AtMS, string(entry.Status), entry.DurationMS, entry.ErrorClass)
		}
	}
	view.Requests = observation.Requests
	view.OK = observation.OK
	view.Failed = observation.Failed
	view.Interrupted = observation.Interrupted
	if rate, ok := observation.ErrorRate(); ok {
		view.Measured = true
		view.ErrorRate = &rate
	}
	if rate, ok := observation.CompletionRate(); ok {
		view.CompletionRate = &rate
	}
	for _, q := range observation.Percentiles(50, 90, 95, 99) {
		view.Percentiles = append(view.Percentiles, ObservationPercentile{Percentile: q.Percentile, ValueMS: q.ValueMS})
	}
	names := make([]string, 0, len(observation.ErrorClasses))
	for name := range observation.ErrorClasses {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		view.ErrorClasses = append(view.ErrorClasses, ObservationErrorClass{Class: name, Count: observation.ErrorClasses[name]})
	}
	if sliding != nil {
		for _, w := range sliding.Windows() {
			out := ObservationWindow{StartMS: w.StartMS, Requests: w.Observation.Requests, Failed: w.Observation.Failed, Interrupted: w.Observation.Interrupted}
			for _, q := range w.Observation.Percentiles(50, 95) {
				out.Percentiles = append(out.Percentiles, ObservationPercentile{Percentile: q.Percentile, ValueMS: q.ValueMS})
			}
			view.Windows = append(view.Windows, out)
		}
	}
	return view
}
