package gateway

import "sort"

// ProjectBill is one project's total across a set of entries. A blank
// Project is reported as "unassigned" rather than dropped: entries written
// before project labels existed must still be visible, not silently merged
// into a project that happens to have no name.
const UnassignedProject = "(unassigned)"

type ProjectBill struct {
	Project  string
	Requests int
	Unpriced int
	Micro    int64
	Usage    map[string]int64
}

// BillByProject groups entries by the project frozen in the ledger at request
// time. It never looks up the current config: a later edit to a token's project
// must not move an earlier request to another project, for the same reason a
// later price edit must not change an earlier charge.
//
// The pricing rule is identical to BillByToken: each entry is priced with the
// table in force at its own timestamp when a history is supplied. Reuse that
// function by turning each project's entries into a single-token bill group.
func BillByProject(current *PriceTable, history *PriceHistory, entries []BillEntry) []ProjectBill {
	groups := map[string][]BillEntry{}
	for _, entry := range entries {
		project := entry.Project
		if project == "" {
			project = UnassignedProject
		}
		groups[project] = append(groups[project], entry)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ProjectBill, 0, len(names))
	for _, name := range names {
		// BillByTokenWithHistory groups by Token, so give every entry the
		// same token id here; the group key is the project itself.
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
		out = append(out, ProjectBill{Project: name, Requests: bill.Requests, Unpriced: bill.Unpriced, Micro: bill.Micro, Usage: bill.Usage})
	}
	return out
}
