package billing

import (
	"sort"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// BillGroupRow is one named subtotal (account or project). The name is the
// value frozen in the ledger, never the current config: relabelling must not
// move an old request.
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

// BillDocument matches gateway bill CLI output shape.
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
	accountBills := gateway.BillByAccount(table, history, billEntries)
	projectBills := gateway.BillByProject(table, history, billEntries)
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
	groupRows := func(names []string, requests []int, unpriced []int, micro []int64) []BillGroupRow {
		out := make([]BillGroupRow, len(names))
		for i := range names {
			out[i] = BillGroupRow{Name: names[i], Requests: requests[i], Unpriced: unpriced[i], Micro: micro[i]}
		}
		return out
	}
	accountNames, accountReq, accountUnpriced, accountMicro := make([]string, len(accountBills)), make([]int, len(accountBills)), make([]int, len(accountBills)), make([]int64, len(accountBills))
	for i, b := range accountBills {
		accountNames[i], accountReq[i], accountUnpriced[i], accountMicro[i] = b.Account, b.Requests, b.Unpriced, b.Micro
	}
	projectNames, projectReq, projectUnpriced, projectMicro := make([]string, len(projectBills)), make([]int, len(projectBills)), make([]int, len(projectBills)), make([]int64, len(projectBills))
	for i, b := range projectBills {
		projectNames[i], projectReq[i], projectUnpriced[i], projectMicro[i] = b.Project, b.Requests, b.Unpriced, b.Micro
	}
	doc := BillDocument{
		SchemaVersion: 1,
		Currency:      cfg.Currency,
		Complete:      unpriced == 0 && interrupted == 0,
		Unpriced:      unpriced,
		Interrupted:   interrupted,
		Tokens:        rows,
		Accounts:      groupRows(accountNames, accountReq, accountUnpriced, accountMicro),
		Projects:      groupRows(projectNames, projectReq, projectUnpriced, projectMicro),
	}
	doc.MicroUnit = "1e-6 " + currencyLabel(cfg.Currency)
	return doc, nil
}
