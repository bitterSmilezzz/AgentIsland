package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// runGatewayCache is the GW-15 CLI entry: agentisland-core gateway cache stats
// --state-dir <dir>. It reports what the exact-answer cache avoided, read from
// the journal.
//
// Savings are computed from ledger records rather than from an in-process
// counter: a counter restarts at zero with the process, so it would report "no
// savings" every time the gateway restarts. The journal is what actually
// happened.
func runGatewayCache(args []string) int {
	const usage = "usage: agentisland-core gateway cache stats --state-dir <dir>"
	if len(args) == 0 || args[0] != "stats" {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("gateway cache stats", flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *stateDir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	// A read must not create the directory it was asked to inspect.
	entries, err := ledger.ReadEntries(filepath.Join(*stateDir, "ledger"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: read ledger:", err)
		return 1
	}
	var savings gateway.CacheSavings
	for _, entry := range entries {
		savings.Add(entry.Upstream, string(entry.Status), entry.Usage)
	}
	rate, measured := savings.HitRate()
	out := struct {
		SchemaVersion int `json:"schema_version"`
		Hits          int `json:"hits"`
		Misses        int `json:"misses"`
		// Measured says whether there was anything to compute a rate from.
		// False means "not measured", never "no hits".
		Measured bool     `json:"measured"`
		HitRate  *float64 `json:"hit_rate,omitempty"`
		// AvoidedUsage is the upstream usage the hits saved. Empty is reported
		// as absent, and hits whose stored usage was unknown are counted
		// separately so a partial total never looks complete.
		AvoidedUsage map[string]int64 `json:"avoided_usage,omitempty"`
		Unrecorded   int              `json:"unrecorded_hits"`
	}{SchemaVersion: 1, Hits: savings.Hits, Misses: savings.Misses, Measured: measured,
		AvoidedUsage: savings.Usage, Unrecorded: savings.Unrecorded}
	if measured {
		out.HitRate = &rate
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}
