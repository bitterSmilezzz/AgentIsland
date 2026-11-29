package config

import "agentisland.local/core/gateway"

// validatePrices reports a price table that could not produce an explainable
// bill. The table itself decides; this only names the block.
func validatePrices(cfg Config, add func(string, string)) {
	if len(cfg.Prices) == 0 {
		return
	}
	if _, err := gateway.NewPriceTable(cfg.Prices); err != nil {
		add("prices", err.Error())
	}
}

// PriceTable builds the billing table for this configuration.
func (c Config) PriceTable() (*gateway.PriceTable, error) {
	return gateway.NewPriceTable(c.Prices)
}
