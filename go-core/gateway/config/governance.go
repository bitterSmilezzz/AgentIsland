package config

import "agentisland.local/core/gateway"

// validateGovernance reports a governance block whose stages could not run
// correctly. The dial itself decides; this names the block.
func validateGovernance(cfg Config, add func(string, string)) {
	if _, err := cfg.Governance.ActiveStages(); err != nil {
		add("governance.stages", err.Error())
	}
}

// ActiveGovernance returns the stages this configuration will run.
func (c Config) ActiveGovernance() ([]gateway.StageConfig, error) {
	return c.Governance.ActiveStages()
}
