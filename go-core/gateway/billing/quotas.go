package billing

import (
	"sort"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// Quota scopes. They are the three allowances the gateway enforces, and they
// are reported separately because they are raised in different places: a token
// cap belongs to whoever owns the token, a group cap to whoever owns the
// group, and a route cap to whoever owns the route.
const (
	QuotaRoute = "route"
	QuotaGroup = "group"
	QuotaToken = "token"
)

// QuotaRow is one declared allowance and how much of it the ledger says is
// spent.
//
// Limit is the declared total and Used is what the journal recorded. Both are
// token counts, not money: an allowance is compared against tokens when the
// request is admitted, so reporting money here would be a number the gateway
// never enforced.
type QuotaRow struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
	Used  uint64 `json:"used"`
	Limit uint64 `json:"limit"`
}

// QuotasFromLedger reports every declared allowance with its recorded usage.
//
// The attribution rules are the ones enforcement uses, not a second
// definition: a cache hit spent nothing upstream and is skipped, and usage is
// the input plus output counts (cached and reasoning detail are parts of those
// two, not extra). A route is attributed by the frozen route model; a group by
// the frozen group id it was charged to; a token by its id.
//
// Only declared allowances are listed. A route, group or token nobody gave a
// budget to is not a limit of zero — it is unlimited — and listing it would
// invent a cap the operator never wrote.
func QuotasFromLedger(cfg *config.Config, entries []ledger.Entry) []QuotaRow {
	type key struct{ scope, name string }
	used := map[key]uint64{}
	for _, entry := range entries {
		total := spentTokens(entry)
		if total == 0 {
			continue
		}
		if entry.Model != "" {
			used[key{QuotaRoute, entry.Model}] += total
		}
		if entry.GroupID != "" {
			used[key{QuotaGroup, entry.GroupID}] += total
		}
		if entry.Token != "" {
			used[key{QuotaToken, entry.Token}] += total
		}
	}

	rows := make([]QuotaRow, 0, len(cfg.Routes)+len(cfg.Groups)+len(cfg.Tokens))
	for _, route := range cfg.Routes {
		if route.Budget == 0 {
			continue
		}
		rows = append(rows, QuotaRow{Scope: QuotaRoute, Name: route.Model, Used: used[key{QuotaRoute, route.Model}], Limit: route.Budget})
	}
	for _, group := range cfg.Groups {
		if group.Budget == 0 {
			continue
		}
		// The group is attributed by the frozen id, which is derived the same
		// way enforcement derives it. Looking up members from the current
		// config instead would move a token's old spend into its new group.
		id := ledger.NewID("quota-group", group.Name)
		rows = append(rows, QuotaRow{Scope: QuotaGroup, Name: group.Name, Used: used[key{QuotaGroup, id}], Limit: group.Budget})
	}
	for _, token := range cfg.Tokens {
		if token.Budget == 0 {
			continue
		}
		rows = append(rows, QuotaRow{Scope: QuotaToken, Name: token.ID, Used: used[key{QuotaToken, token.ID}], Limit: token.Budget})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Scope != rows[j].Scope {
			return rows[i].Scope < rows[j].Scope
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// spentTokens is the amount one ledger record cost against an allowance.
//
// It is the same arithmetic enforcement applies when it checks a budget:
// the upstream usage (nil for a cache hit, which spent nothing) with the
// input and output counts added.
func spentTokens(entry ledger.Entry) uint64 {
	usage := gateway.SpendUsage(entry.Upstream, entry.Usage)
	if usage == nil {
		return 0
	}
	var total uint64
	for _, field := range [...]string{"input", "output"} {
		if value := usage[field]; value > 0 {
			total = gateway.ReserveInFlight(total, uint64(value))
		}
	}
	return total
}
