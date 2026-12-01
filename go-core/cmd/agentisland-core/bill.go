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
// It prints one JSON document with token and project subtotals and the
// completeness of pricing for the reconciled journal.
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
	interrupted := 0
	for _, entry := range entries {
		if gateway.IsCacheHit(entry.Upstream) {
			continue
		}
		switch entry.Status {
		case ledger.StatusInterrupted:
			// An upstream attempt may have consumed tokens before interruption.
			interrupted++
			continue
		case ledger.StatusOK, ledger.StatusFailed:
		default:
			continue
		}
		billEntries = append(billEntries, gateway.BillEntry{
			Token: entry.Token, Model: entry.Model, Group: groups[entry.Token], Usage: entry.Usage,
			AtMS: entry.AtMS, Project: entry.Project, Account: entry.Account,
		})
	}
	// BillByToken prices each entry against the table resolved for its time.
	// An entry before the first declared version is listed as unpriced: no
	// table existed then, and applying today's rates would rewrite history.
	bills := gateway.BillByTokenWithHistory(table, history, billEntries)
	projects := gateway.BillByProject(table, history, billEntries)
	accounts := gateway.BillByAccount(table, history, billEntries)
	// Sum one grouping. The project view covers the same entries.
	unpriced := 0
	for _, bill := range bills {
		unpriced += bill.Unpriced
	}
	out := struct {
		SchemaVersion int                   `json:"schema_version"`
		Currency      string                `json:"currency,omitempty"`
		MicroUnit     string                `json:"micro_unit"`
		Complete      bool                  `json:"complete"`
		Unpriced      int                   `json:"unpriced"`
		Interrupted   int                   `json:"interrupted"`
		Tokens        []gateway.TokenBill   `json:"tokens"`
		Projects      []gateway.ProjectBill `json:"projects"`
		Accounts      []gateway.AccountBill `json:"accounts"`
	}{SchemaVersion: 1, Currency: cfg.Currency, Complete: unpriced == 0 && interrupted == 0, Unpriced: unpriced, Interrupted: interrupted,
		Tokens: bills, Projects: projects, Accounts: accounts}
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
