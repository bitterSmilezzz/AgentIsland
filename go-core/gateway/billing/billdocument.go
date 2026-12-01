package billing

import (
	"sort"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// BillGroupRow is one named subtotal (account, project or model). The name is
// the value frozen in the ledger, never the current config: relabelling must
// not move an old request.
type BillGroupRow struct {
	Name     string `json:"name"`
	Requests int    `json:"requests"`
	Unpriced int    `json:"unpriced"`
	Micro    int64  `json:"micro"`
}

// BillTokenRow is one token subtotal for JSON consumers (CLI and desktop).
type BillTokenRow struct {
	Token    string           `json:"token"`
	Group    string           `json:"group,omitempty"`
	Requests int              `json:"requests"`
	Unpriced int              `json:"unpriced"`
	Micro    int64            `json:"micro"`
	Usage    map[string]int64 `json:"usage,omitempty"`
}

// BillDocument is the read-only bill shape the desktop panel consumes.
//
// Every grouping prices each entry with the table in force at that entry's own
// timestamp, so a later price edit cannot rewrite an earlier charge.
type BillDocument struct {
	SchemaVersion int            `json:"schema_version"`
	Currency      string         `json:"currency,omitempty"`
	MicroUnit     string         `json:"micro_unit"`
	Complete      bool           `json:"complete"`
	Unpriced      int            `json:"unpriced"`
	Interrupted   int            `json:"interrupted"`
	Tokens        []BillTokenRow `json:"tokens"`
	Accounts      []BillGroupRow `json:"accounts"`
	Projects      []BillGroupRow `json:"projects"`
	Models        []BillGroupRow `json:"models"`
}

func currencyLabel(currency string) string {
	if currency == "" {
		return "(currency not declared)"
	}
	return currency
}

// BillEntriesFromLedger applies the same inclusion rules as gateway bill.
func BillEntriesFromLedger(cfg *config.Config, entries []ledger.Entry) ([]gateway.BillEntry, int) {
	groups := map[string]string{}
	for _, token := range cfg.Tokens {
		groups[token.ID] = token.Group
	}
	out := make([]gateway.BillEntry, 0, len(entries))
	interrupted := 0
	for _, entry := range entries {
		if gateway.IsCacheHit(entry.Upstream) {
			continue
		}
		switch entry.Status {
		case ledger.StatusInterrupted:
			interrupted++
			continue
		case ledger.StatusOK, ledger.StatusFailed:
		default:
			continue
		}
		out = append(out, gateway.BillEntry{
			Token: entry.Token, Model: entry.Model, Group: groups[entry.Token],
			Usage: entry.Usage, AtMS: entry.AtMS, Project: entry.Project, Account: entry.Account,
		})
	}
	return out, interrupted
}

// BuildBillDocument prices reconciled ledger rows with cfg's tables.
func BuildBillDocument(cfg *config.Config, entries []ledger.Entry) (BillDocument, error) {
	table, err := cfg.PriceTable()
	if err != nil {
		return BillDocument{}, err
	}
	var history *gateway.PriceHistory
	if len(cfg.PriceHistory) > 0 {
		history, err = cfg.PriceHistoryTable()
		if err != nil {
			return BillDocument{}, err
		}
	}
	billEntries, interrupted := BillEntriesFromLedger(cfg, entries)
	bills := gateway.BillByTokenWithHistory(table, history, billEntries)

	rows := make([]BillTokenRow, 0, len(bills))
	unpriced := 0
	for _, b := range bills {
		unpriced += b.Unpriced
		rows = append(rows, BillTokenRow{
			Token: b.Token, Group: b.Group, Requests: b.Requests,
			Unpriced: b.Unpriced, Micro: b.Micro, Usage: b.Usage,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Token < rows[j].Token })

	// Three groupings share one shape; only the grouping key differs. Each list
	// is built the same way so no field can go missing in one of them.
	accounts := gateway.BillByAccount(table, history, billEntries)
	accountRows := make([]BillGroupRow, 0, len(accounts))
	for _, b := range accounts {
		accountRows = append(accountRows, BillGroupRow{Name: b.Account, Requests: b.Requests, Unpriced: b.Unpriced, Micro: b.Micro})
	}
	projects := gateway.BillByProject(table, history, billEntries)
	projectRows := make([]BillGroupRow, 0, len(projects))
	for _, b := range projects {
		projectRows = append(projectRows, BillGroupRow{Name: b.Project, Requests: b.Requests, Unpriced: b.Unpriced, Micro: b.Micro})
	}
	models := gateway.BillByModel(table, history, billEntries)
	modelRows := make([]BillGroupRow, 0, len(models))
	for _, b := range models {
		modelRows = append(modelRows, BillGroupRow{Name: b.Model, Requests: b.Requests, Unpriced: b.Unpriced, Micro: b.Micro})
	}

	doc := BillDocument{
		SchemaVersion: 1,
		Currency:      cfg.Currency,
		Complete:      unpriced == 0 && interrupted == 0,
		Unpriced:      unpriced,
		Interrupted:   interrupted,
		Tokens:        rows,
		Accounts:      accountRows,
		Projects:      projectRows,
		Models:        modelRows,
	}
	doc.MicroUnit = "1e-6 " + currencyLabel(cfg.Currency)
	return doc, nil
}
