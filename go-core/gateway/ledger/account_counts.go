package ledger

import "sort"

// UnassignedAccount labels intents whose upstream declared no billing account.
// Keep in sync with gateway.UnassignedAccount.
const UnassignedAccount = "(unassigned)"

// AccountIntentCount is one frozen billing account and how many intents name it.
// Counts are diagnostic, not priced: the panel has no price table.
type AccountIntentCount struct {
	Name    string `json:"name"`
	Intents int    `json:"intents"`
}

// CountAccountsByIntent groups reconciled entries by the account frozen on the
// intent. Each distinct RequestID still produces at most one intent row per
// attempt; cache hits have no upstream call but still carry an empty account.
func CountAccountsByIntent(entries []Entry) []AccountIntentCount {
	groups := map[string]int{}
	for _, entry := range entries {
		name := entry.Account
		if name == "" {
			name = UnassignedAccount
		}
		groups[name]++
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]AccountIntentCount, 0, len(names))
	for _, name := range names {
		out = append(out, AccountIntentCount{Name: name, Intents: groups[name]})
	}
	return out
}
