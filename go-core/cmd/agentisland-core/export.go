package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/otlp"
)

// runGatewayExport is the B5 CLI entry: agentisland-core gateway export
// --state-dir <dir> --endpoint <url>.
//
// It reads the journal, renders the request-side readings, and posts one OTLP
// payload. The endpoint check is the otlp package's: https anywhere, http only
// to loopback, because a metrics push carries operational detail about the
// machine.
func runGatewayExport(args []string) int {
	flags := flag.NewFlagSet("gateway export", flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	endpoint := flags.String("endpoint", "", "OTLP/HTTP metrics endpoint")
	nowMS := flags.Int64("now", 0, "reference time in Unix milliseconds; 0 means the wall clock")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *stateDir == "" || *endpoint == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway export --state-dir <dir> --endpoint <url>")
		return 2
	}
	if _, err := otlp.Endpoint(*endpoint); err != nil {
		// A bad endpoint is the caller's mistake, not a runtime failure.
		fmt.Fprintln(os.Stderr, "gateway:", err)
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
	var observation gateway.Observation
	tokensTotal := int64(0)
	for _, entry := range entries {
		// A cache hit was served without an upstream call. It is a served
		// request, but it spent nothing and its recorded 0ms is not a latency
		// reading — exporting either would misreport the same period the bill
		// reports on.
		if gateway.IsCacheHit(entry.Upstream) {
			observation.AddServed(string(entry.Status))
			continue
		}
		observation.Add(string(entry.Status), entry.DurationMS, entry.ErrorClass)
		usage := gateway.SpendUsage(entry.Upstream, entry.Usage)
		for _, key := range []string{"input", "output"} {
			if value := usage[key]; value > 0 {
				tokensTotal += value
			}
		}
	}
	requests := int64(observation.Requests)
	errorsCount := int64(observation.Failed)
	interrupted := int64(observation.Interrupted)
	counts := otlp.GatewayRequestCounts(ledger.CountRequests(entries))
	gatewaySnapshot := &otlp.GatewaySnapshot{
		RequestCounts: &counts,
		Requests:      requests, Errors: errorsCount, Interrupted: interrupted,
	}
	// The percentile is only reported when there is a measured sample: a zero
	// p95 would read as "fast" when it means "nothing measured".
	if value, ok := observation.Percentile(95); ok {
		gatewaySnapshot.P95MS = &value
	}
	// The clock is injectable so a test can assert the payload's timestamp
	// instead of depending on when it happens to run.
	at := time.Now()
	if *nowMS != 0 {
		at = time.UnixMilli(*nowMS)
	}
	// entriesCounted is the denominator the dashboard cannot derive from the
	// aggregates: without it, "12 errors" cannot be checked against the ledger,
	// and a mismatch has no starting point for an investigation.
	receipt, err := otlp.Export(*endpoint, otlp.Snapshot{TokensTotal: tokensTotal, Gateway: gatewaySnapshot, EntriesCounted: int64(len(entries))}, at)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(receipt)
	return 0
}
