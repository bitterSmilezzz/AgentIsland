package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// runGatewayStats is the B5 CLI entry: agentisland-core gateway stats
// --state-dir <dir>. It prints one JSON summary of what the journal recorded.
//
// Percentiles are computed only from requests that produced a result; the
// interrupted count is reported separately so a stuck request never looks fast.
func runGatewayStats(args []string) int {
	flags := flag.NewFlagSet("gateway stats", flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	model := flags.String("model", "", "restrict to one model")
	windowMS := flags.Int64("window-ms", 0, "bucket requests into sliding windows of this width; 0 keeps the single aggregate")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *stateDir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway stats --state-dir <dir> [--model <name>] [--window-ms <width>]")
		return 2
	}
	journal, err := ledger.New(filepath.Join(*stateDir, "ledger"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	entries, err := journal.Reconcile()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: ledger reconcile:", err)
		return 2
	}
	if *model != "" {
		entries = slices.DeleteFunc(entries, func(entry ledger.Entry) bool { return entry.Model != *model })
	}
	var observation gateway.Observation
	var sliding *gateway.Sliding
	if *windowMS > 0 {
		// The observation time is the newest recorded request, not the wall
		// clock: a later reader must not silently slide the buckets and change
		// what an earlier call reported.
		nowMS := int64(0)
		for _, entry := range entries {
			if entry.AtMS > nowMS {
				nowMS = entry.AtMS
			}
		}
		// Keep four windows: enough to see a trend, bounded so a long journal
		// cannot grow the answer without limit.
		sliding, _ = gateway.NewSliding(*windowMS, nowMS, 4)
	}
	for _, entry := range entries {
		// A cache hit was served without an upstream call: it counts as a served
		// request, and it has no latency to contribute. Its recorded 0 is
		// "nothing was measured", so feeding it to the percentiles would report
		// an instant answer for a slow service.
		if gateway.IsCacheHit(entry.Upstream) {
			observation.AddServed(string(entry.Status))
			if sliding != nil {
				sliding.AddServed(entry.AtMS, string(entry.Status))
			}
			continue
		}
		observation.Add(string(entry.Status), durationOf(entry), entry.ErrorClass)
		if sliding != nil {
			sliding.Add(entry.AtMS, string(entry.Status), durationOf(entry), entry.ErrorClass)
		}
	}
	type metric struct {
		Percentile float64 `json:"percentile"`
		ValueMS    int64   `json:"value_ms"`
	}
	type windowOut struct {
		StartMS     int64    `json:"start_ms"`
		Requests    int      `json:"requests"`
		OK          int      `json:"ok"`
		Failed      int      `json:"failed"`
		Interrupted int      `json:"interrupted"`
		Percentiles []metric `json:"percentiles"`
	}
	out := struct {
		ledger.RequestCounts
		SchemaVersion int    `json:"schema_version"`
		Model         string `json:"model,omitempty"`
		// Requests is the number of served journal entries, not the number of
		// client requests: one request retried three times records three entries.
		// The count stays entry-based on purpose so earlier readers keep their
		// meaning (TestGatewayStatsSeparatesRequestsFromAttempts pins it). Read
		// RecordedRequests for the de-duplicated per-RequestID figure; a reader
		// that reports "requests" as client submissions must use that one.
		Requests    int `json:"requests"`
		OK          int `json:"ok"`
		Failed      int `json:"failed"`
		Interrupted int `json:"interrupted"`
		// Measured reports whether there was data to compute the rates from.
		// False means "not measured", never "healthy".
		Measured     bool           `json:"measured"`
		ErrorRate    *float64       `json:"error_rate,omitempty"`
		CompletRate  *float64       `json:"completion_rate,omitempty"`
		Percentiles  []metric       `json:"percentiles"`
		ErrorClasses map[string]int `json:"error_classes,omitempty"`
		Windows      []windowOut    `json:"windows,omitempty"`
	}{RequestCounts: ledger.CountRequests(entries), SchemaVersion: 1, Model: *model, Requests: observation.Requests, OK: observation.OK,
		Failed: observation.Failed, Interrupted: observation.Interrupted,
		ErrorClasses: observation.ErrorClasses}
	if rate, ok := observation.ErrorRate(); ok {
		out.Measured = true
		out.ErrorRate = &rate
	}
	if rate, ok := observation.CompletionRate(); ok {
		out.CompletRate = &rate
	}
	for _, q := range observation.Percentiles(50, 90, 95, 99) {
		out.Percentiles = append(out.Percentiles, metric{Percentile: q.Percentile})
		out.Percentiles[len(out.Percentiles)-1].ValueMS = q.ValueMS
	}
	if sliding != nil {
		for _, w := range sliding.Windows() {
			wo := windowOut{StartMS: w.StartMS, Requests: w.Observation.Requests, OK: w.Observation.OK,
				Failed: w.Observation.Failed, Interrupted: w.Observation.Interrupted}
			for _, q := range w.Observation.Percentiles(50, 90, 95, 99) {
				wo.Percentiles = append(wo.Percentiles, metric{Percentile: q.Percentile, ValueMS: q.ValueMS})
			}
			out.Windows = append(out.Windows, wo)
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}

// durationOf reads the elapsed time of a reconciled entry. The ledger's Entry
// keeps the status and usage but not the duration, so a missing duration is
// reported as 0 for percentile purposes rather than invented.
func durationOf(entry ledger.Entry) int64 { return entry.DurationMS }
