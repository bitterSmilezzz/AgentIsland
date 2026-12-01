package gateway

import "sort"

// UnassignedAccount is the bucket for entries whose upstream declared no
// account. It is named, not dropped: an account total that silently leaves out
// unlabelled spend is the same failure as a bill that omits unpriced requests.
const UnassignedAccount = "(unassigned)"

// AccountBill is one upstream billing account's total.
type AccountBill struct {
	Account  string
	Requests int
	Unpriced int
	Micro    int64
	Usage    map[string]int64
}

// BillByAccount groups entries by the account frozen in the ledger at request
// time. It never looks up the current config: relabelling an upstream must not
// move an earlier request to another account, for the same reason a later price
// edit must not change an earlier charge.
//
// Pricing is BillByToken's, per entry, with the table in force at that entry's
// own timestamp: the account is a grouping key, not a second pricing rule.
func BillByAccount(current *PriceTable, history *PriceHistory, entries []BillEntry) []AccountBill {
	groups := map[string][]BillEntry{}
	for _, entry := range entries {
		account := entry.Account
		if account == "" {
			account = UnassignedAccount
		}
		groups[account] = append(groups[account], entry)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]AccountBill, 0, len(names))
	for _, name := range names {
		// BillByTokenWithHistory groups by token, so give every entry the same
		// token id: here the group key is the account itself.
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
		out = append(out, AccountBill{Account: name, Requests: bill.Requests, Unpriced: bill.Unpriced, Micro: bill.Micro, Usage: bill.Usage})
	}
	return out
}
