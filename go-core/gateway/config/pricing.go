package config

import (
	"strings"

	"agentisland.local/core/gateway"
)

// validatePrices reports a price table that could not produce an explainable
// bill. The table itself decides; this only names the block.
func validatePrices(cfg Config, add func(string, string)) {
	currency := strings.TrimSpace(cfg.Currency)
	if len(cfg.Prices) > 0 && currency == "" {
		// A bill without a unit is a number nobody can act on: 150 micro-units
		// of what? An empty currency is refused rather than defaulted, because
		// guessing USD would quietly misprice every non-USD deployment.
		add("currency", "must be declared when a price table is present")
	}
	if len(cfg.Prices) == 0 && len(cfg.PriceHistory) == 0 {
		if currency != "" {
			// A currency with no price table prices nothing; declaring it looks
			// like billing is configured when nothing is.
			add("currency", "declares a currency but no price table is declared")
		}
		return
	}
	if len(cfg.Prices) > 0 {
		if _, err := gateway.NewPriceTable(cfg.Prices); err != nil {
			add("prices", err.Error())
		}
	}
	if len(cfg.PriceHistory) > 0 {
		if _, err := gateway.NewPriceHistory(cfg.PriceHistory); err != nil {
			add("price_history", err.Error())
		}
	}
}

// PriceTable builds the billing table for this configuration.
func (c Config) PriceTable() (*gateway.PriceTable, error) {
	return gateway.NewPriceTable(c.Prices)
}

// PriceHistoryTable builds the effective-table resolver for this configuration.
func (c Config) PriceHistoryTable() (*gateway.PriceHistory, error) {
	return gateway.NewPriceHistory(c.PriceHistory)
}
