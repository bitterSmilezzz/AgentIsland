package server

import (
	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
)

// govern applies the declared stages at one point and reports whether the
// request may proceed.
//
// A disabled plane returns immediately: that is the switch the acceptance is
// about, and it is checked here rather than at load so a stage list cannot run
// by accident. A denial is a 403 that names the stage, never the pattern, and
// the caller writes no ledger entry because nothing was sent.
func (s *Server) govern(point, model string, bodyBytes int) (denied bool, stage string) {
	if !s.cfg.Governance.Enabled {
		return false, ""
	}
	for _, verdict := range gateway.ApplyStages(s.governanceStages(), point, model, bodyBytes) {
		if verdict.Denied {
			return true, verdict.Name
		}
	}
	return false, ""
}

// governanceStages returns the validated stage list once, built at construction.
func (s *Server) governanceStages() []gateway.StageConfig {
	return s.stages
}

// buildGovernance validates the block and returns the stages that will run.
func buildGovernance(cfg config.Config) ([]gateway.StageConfig, error) {
	return cfg.ActiveGovernance()
}
