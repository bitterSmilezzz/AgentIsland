package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentisland.local/core/gateway/ledger"
)

// runGatewayQuery is the GW-14 CLI entry: agentisland-core gateway query
// --state-dir <dir> [filters]. It reads the ledger (reconciled, read-only) and
// prints the matching entries as JSON in journal order.
//
// The flag filters mirror ledger.Query's fields: all given conditions are ANDed,
// the time window is half-open [since-ms, until-ms), and the result order is the
// ledger order. A zero filter set prints everything.
func runGatewayQuery(args []string) int {
	flags := flag.NewFlagSet("gateway query", flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	sinceMS := flags.Int64("since-ms", 0, "include entries with at_ms >= this Unix ms")
	untilMS := flags.Int64("until-ms", 0, "include entries with at_ms < this Unix ms")
	model := flags.String("model", "", "exact upstream model")
	requested := flags.String("requested", "", "exact requested model before rewrite")
	upstream := flags.String("upstream", "", "exact upstream name")
	status := flags.String("status", "", "ok | failed | interrupted")
	codes := flags.String("codes", "", "comma-separated error classes (any may match)")
	minDuration := flags.Int64("min-duration-ms", 0, "include measured attempts with duration_ms >= this")
	maxDuration := flags.Int64("max-duration-ms", 0, "include measured attempts with duration_ms <= this")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *stateDir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway query --state-dir <dir> [--since-ms N] [--until-ms N] [--model M] [--requested R] [--upstream U] [--status S] [--codes a,b] [--min-duration-ms N] [--max-duration-ms N]")
		return 2
	}
	if *sinceMS < 0 || *untilMS < 0 {
		fmt.Fprintln(os.Stderr, "gateway query: time bounds must be non-negative")
		return 2
	}
	if *sinceMS > 0 && *untilMS > 0 && *untilMS < *sinceMS {
		fmt.Fprintln(os.Stderr, "gateway query: until-ms precedes since-ms")
		return 2
	}
	if *minDuration < 0 || *maxDuration < 0 {
		fmt.Fprintln(os.Stderr, "gateway query: duration bounds must be non-negative")
		return 2
	}
	if *minDuration > 0 && *maxDuration > 0 && *maxDuration < *minDuration {
		fmt.Fprintln(os.Stderr, "gateway query: max-duration-ms precedes min-duration-ms")
		return 2
	}
	query := ledger.Query{
		SinceMS: *sinceMS, UntilMS: *untilMS,
		Model: *model, Requested: *requested, Upstream: *upstream,
		Status:        ledger.Status(*status),
		MinDurationMS: *minDuration, MaxDurationMS: *maxDuration,
	}
	if s := strings.TrimSpace(*codes); s != "" {
		for _, part := range strings.Split(s, ",") {
			if c := strings.TrimSpace(part); c != "" {
				query.Codes = append(query.Codes, c)
			}
		}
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
	matched := ledger.QueryEntries(entries, query)
	out := struct {
		SchemaVersion int            `json:"schema_version"`
		Entries       []ledger.Entry `json:"entries"`
	}{SchemaVersion: 1, Entries: matched}
	if matched == nil {
		out.Entries = []ledger.Entry{}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway query:", err)
		return 1
	}
	return 0
}
