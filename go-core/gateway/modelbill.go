package gateway

import "sort"

// UnassignedModel is the bucket for entries whose ledger row carries no model.
// It is named rather than dropped, for the same reason accounts and projects
// are: a total that silently omits unlabelled spend is not a total.
const UnassignedModel = "(unassigned)"

// ModelBill is one route model's total across a set of entries.
//
// The key is the model frozen on the intent, which is the name the price table
// prices. It is deliberately NOT the upstream spelling a candidate may override:
// that spelling is an addressing detail, not a second billable identity.
type ModelBill struct {
	Model    string
	Requests int
	Unpriced int
	Micro    int64
	Usage    map[string]int64
}

// BillByModel groups entries by the route model frozen at request time.
//
// Pricing is BillByToken's, per entry, with the table in force at that entry's
// own timestamp. Reuse it by giving each model's entries one synthetic token id:
// here the grouping key is the model itself, not a second pricing rule.
func BillByModel(current *PriceTable, history *PriceHistory, entries []BillEntry) []ModelBill {
	groups := map[string][]BillEntry{}
	for _, entry := range entries {
		model := entry.Model
		if model == "" {
			model = UnassignedModel
		}
		groups[model] = append(groups[model], entry)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ModelBill, 0, len(names))
	for _, name := range names {
		grouped := make([]BillEntry, 0, len(groups[name]))
		for _, entry := range groups[name] {
			entry.Token = name
			grouped = append(grouped, entry)
		}
		bills := BillByTokenWithHistory(current, history, grouped)
		if len(bills) == 0 {
			continue
		}
		bill := bills[0]
		out = append(out, ModelBill{Model: name, Requests: bill.Requests, Unpriced: bill.Unpriced, Micro: bill.Micro, Usage: bill.Usage})
	}
	return out
}
