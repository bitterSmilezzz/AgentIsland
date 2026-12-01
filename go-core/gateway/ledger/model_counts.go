package ledger

import "sort"

// UnassignedModel labels intents with no model on the reconciled entry.
const UnassignedModel = "(unassigned)"

// ModelIntentCount is one route-priced model and how many ledger rows name it.
// The panel has no price table; this is not gateway bill.
type ModelIntentCount struct {
	Name    string `json:"name"`
	Intents int    `json:"intents"`
}

// CountModelsByIntent groups entries by the model frozen on the intent.
// This is the route model the price table keys on, not the upstream spelling.
func CountModelsByIntent(entries []Entry) []ModelIntentCount {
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
	out := make([]ModelIntentCount, 0, len(names))
	for _, name := range names {
		out = append(out, ModelIntentCount{Name: name, Intents: groups[name]})
	}
	return out
}
