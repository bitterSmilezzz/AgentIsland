package billing

import (
	"sort"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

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
	doc := BillDocument{
		SchemaVersion: 1,
		Currency:      cfg.Currency,
		Complete:      unpriced == 0 && interrupted == 0,
		Unpriced:      unpriced,
		Interrupted:   interrupted,
		Tokens:        rows,
	}
	doc.MicroUnit = "1e-6 " + currencyLabel(cfg.Currency)
	return doc, nil
}
