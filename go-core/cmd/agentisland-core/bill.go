package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// currencyOrDefault words the micro-unit line. An undeclared currency is named
// as undeclared instead of being filled in with a likely guess.
func currencyOrDefault(currency string) string {
	if currency == "" {
		return "(currency not declared)"
	}
	return currency
}

// runGatewayBill is the B4 CLI entry: agentisland-core gateway bill
// --config <file> --state-dir <dir>.
//
// It prints one JSON document per token. An unpriced model and an unrecorded
// usage are counted separately, so a total never looks complete when it is not.
func runGatewayBill(args []string) int {
	flags := flag.NewFlagSet("gateway bill", flag.ContinueOnError)
	configPath := flags.String("config", "", "path to gateway config.yaml")
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || *stateDir == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway bill --config <file> --state-dir <dir>")
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	table, err := cfg.PriceTable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	// With a declared history, every entry is priced by the table in force at
	// its own timestamp. Without one, behaviour is unchanged: the single
	// current table prices everything, as it always has.
	var history *gateway.PriceHistory
	if len(cfg.PriceHistory) > 0 {
		history, err = cfg.PriceHistoryTable()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway:", err)
			return 2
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
	groups := map[string]string{}
	for _, token := range cfg.Tokens {
		groups[token.ID] = token.Group
	}
	billEntries := make([]gateway.BillEntry, 0, len(entries))
	for _, entry := range entries {
		// A refused or unfinished request is not billable. Interrupted means
		// the journal never saw a result, and rejected means nothing was sent.
		if entry.Status != ledger.StatusOK && entry.Status != ledger.StatusFailed {
			continue
		}
		// A cache hit never reached an upstream, so there is nothing to price.
		// Its recorded usage is the usage it avoided — keeping it here would bill
		// the same tokens twice, once for the call that stored the answer and once
		// for every hit it served. The cache's own view keeps that figure:
		// "gateway cache stats".
		if gateway.IsCacheHit(entry.Upstream) {
			continue
		}
		billEntries = append(billEntries, gateway.BillEntry{
			Token: entry.Token, Model: entry.Model, Group: groups[entry.Token], Usage: entry.Usage,
			AtMS: entry.AtMS, Project: entry.Project,
		})
	}
	// BillByToken prices each entry against the table resolved for its time.
	// An entry before the first declared version is listed as unpriced: no
	// table existed then, and applying today's rates would rewrite history.
	bills := gateway.BillByTokenWithHistory(table, history, billEntries)
	projects := gateway.BillByProject(table, history, billEntries)
	// The amounts are micro-units of this currency. It is echoed rather than
	// assumed: a bill whose unit is unknown cannot be paid or reconciled.
	out := struct {
		SchemaVersion int                   `json:"schema_version"`
		Currency      string                `json:"currency,omitempty"`
		MicroUnit     string                `json:"micro_unit"`
		Tokens        []gateway.TokenBill   `json:"tokens"`
		Projects      []gateway.ProjectBill `json:"projects"`
	}{SchemaVersion: 1, Currency: cfg.Currency, Tokens: bills, Projects: projects}
	// The unit is stated rather than left to the reader: every amount below is
	// integer micro-units, i.e. 1/1,000,000 of the declared currency.
	out.MicroUnit = "1e-6 " + currencyOrDefault(cfg.Currency)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}
