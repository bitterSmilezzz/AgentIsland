package ledger

import "sort"

// UnassignedModel labels records with no model on the reconciled entry.
const UnassignedModel = "(unassigned)"

// ModelRecordCount is one route-priced model and how many ledger records name
// it. The count is records, not requests, for the same reason as
// AccountRecordCount.
//
// The panel has no price table; this is not gateway bill.
type ModelRecordCount struct {
	Name    string `json:"name"`
	Records int    `json:"records"`
}

// CountModelRecords groups entries by the model frozen on the intent.
// This is the route model the price table keys on, not the upstream spelling.
func CountModelRecords(entries []Entry) []ModelRecordCount {
	groups := map[string]int{}
	for _, entry := range entries {
		name := entry.Model
		if name == "" {
			name = UnassignedModel
		}
		groups[name]++
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ModelRecordCount, 0, len(names))
	for _, name := range names {
		out = append(out, ModelRecordCount{Name: name, Records: groups[name]})
	}
	return out
}
