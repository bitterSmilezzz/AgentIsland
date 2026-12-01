package ledger

import "sort"

// UnassignedAccount labels records whose upstream declared no billing account.
// Keep in sync with gateway.UnassignedAccount.
const UnassignedAccount = "(unassigned)"

// AccountRecordCount is one frozen billing account and how many ledger records
// name it. The count is records, not requests: one request can leave several
// records (an attempt plus its failover), and calling that "intents" would
// promise a number the ledger does not keep.
//
// Counts are diagnostic, not priced: the panel has no price table.
type AccountRecordCount struct {
	Name    string `json:"name"`
	Records int    `json:"records"`
}

// CountAccountRecords groups reconciled entries by the account frozen on the
// intent. A cache hit has no upstream call but still leaves a record, so it
// shows up under the account it was served for.
func CountAccountRecords(entries []Entry) []AccountRecordCount {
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
	out := make([]AccountRecordCount, 0, len(names))
	for _, name := range names {
		out = append(out, AccountRecordCount{Name: name, Records: groups[name]})
	}
	return out
}
