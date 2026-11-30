package server

import (
	"net/http"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
)

// governDecision is what the declared stages decided about one request.
//
// It carries the whole decision, not just the refusal flag. The earlier version
// returned only "denied + stage name", which meant a tag or a truncation the
// stage list had declared was computed and then thrown away: the configuration
// was accepted and did nothing. Everything a stage declares now has a field
// here, so an unused verdict is a visible omission rather than a silent one.
type governDecision struct {
	Denied bool
	// Stage names the refusing stage. It never carries the pattern: a refusal
	// message must not echo what was matched.
	Stage string
	// Tags are the labels the matching stages attached, in declaration order.
	Tags []string
	// TruncatedTo is the response byte ceiling a stage applied, 0 when none.
	TruncatedTo int
}

// govern applies the declared stages at one point.
//
// A disabled plane returns immediately: that is the switch the acceptance is
// about, and it is checked here rather than at load so a stage list cannot run
// by accident. A refusal names the stage but never the pattern, and the caller
// writes no ledger entry because nothing was sent.
func (s *Server) govern(point, model string, bodyBytes int) governDecision {
	if !s.cfg.Governance.Enabled {
		return governDecision{}
	}
	decision := governDecision{}
	for _, verdict := range gateway.ApplyStages(s.governanceStages(), point, model, bodyBytes) {
		if verdict.Denied {
			decision.Denied = true
			decision.Stage = verdict.Name
			if verdict.TruncatedTo > 0 {
				decision.TruncatedTo = verdict.TruncatedTo
			}
			return decision
		}
		if len(verdict.Tags) > 0 {
			// Tags are kept even when a later stage declines: the refusal is
			// what a caller acts on, and dropping the labels would hide which
			// rules had already matched. ApplyStages stops on the first denial,
			// so nothing here contradicts it.
			decision.Tags = append(decision.Tags, verdict.Tags...)
		}
		if verdict.TruncatedTo > 0 {
			// A ceiling is applied by a named stage: without the name the
			// refusal says a limit exists but not which rule set it, and the
			// operator has nothing to edit.
			decision.TruncatedTo = verdict.TruncatedTo
			decision.Stage = verdict.Name
		}
	}
	return decision
}

// governRequest is the ingress check shared by the conversation and endpoint
// surfaces.
//
// It exists so the two ingresses cannot drift: a stage list that refuses one
// surface must refuse the other, and the status code has to be the same
// answer to the same decision. A refusal caused by a declared body ceiling is a
// 413 (the body was too large) rather than a 403 (the model was not allowed),
// because the operator fixes it differently.
//
// The returned decision carries the tags a matching stage attached. They are
// returned rather than dropped here because the ledger is where a tag becomes
// evidence; a caller that ignores them writes a record that cannot explain why
// a request was treated the way it was.
func (s *Server) governRequest(w http.ResponseWriter, model string, bodyBytes int) (governDecision, bool) {
	decision := s.govern(gateway.StageRequest, model, bodyBytes)
	if !decision.Denied {
		return decision, true
	}
	status := http.StatusForbidden
	message := "refused by governance stage " + decision.Stage
	if decision.TruncatedTo > 0 {
		status = http.StatusRequestEntityTooLarge
		message = "request body exceeds the governance ceiling of stage " + decision.Stage
	}
	http.Error(w, message, status)
	return decision, false
}

// governanceStages returns the validated stage list once, built at construction.
func (s *Server) governanceStages() []gateway.StageConfig {
	return s.stages
}

// buildGovernance validates the block and returns the stages that will run.
func buildGovernance(cfg config.Config) ([]gateway.StageConfig, error) {
	return cfg.ActiveGovernance()
}
