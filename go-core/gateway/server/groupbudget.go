package server

import (
	"agentisland.local/core/gateway/config"
)

// groupBudgetTable indexes the declared shared allowances by group name.
func groupBudgetTable(cfg config.Config) map[string]uint64 {
	table := make(map[string]uint64, len(cfg.Groups))
	for _, g := range cfg.Groups {
		table[g.Name] = g.Budget
	}
	return table
}
