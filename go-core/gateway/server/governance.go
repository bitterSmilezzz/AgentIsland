package server

import (
	"errors"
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
	if !s.Config().Governance.Enabled {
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
			// The verdict's Tags are the label values the rule attached, which is
			// what a reader cares about. The rule that attached them is recorded
			// alongside, because a ledger entry saying only "m" cannot answer
			// which stage put it there — and a rule nobody can find is a rule
			// nobody can turn off.
			decision.Tags = append(decision.Tags, governanceTaggedByPrefix+verdict.Name)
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

// applyRewrites runs the declared field rewrites over the body an upstream is
// about to receive, and records the stages that ran as ledger tags.
//
// It runs after routing because the body it rewrites is the routed one: a stage
// may match on the resolved model, and rewriting before alias resolution would
// let the alias map see a field it never asked for.
//
// A body that is not a JSON object cannot carry a field. A matching stage then
// refuses the request instead of forwarding an unmodified body, because an
// operator who declared a rewrite needs to learn it did not happen. The status
// is 500: the mismatch is between configuration and traffic, not between the
// caller and the gateway.
func (s *Server) applyRewrites(w http.ResponseWriter, decision *governDecision, model string, body []byte) ([]byte, bool) {
	if !s.Config().Governance.Enabled {
		return body, true
	}
	result, err := gateway.ApplyRewrites(s.governanceStages(), model, body)
	if err != nil {
		// The message names the stage and the reason code, never the body: a
		// rewrite runs over credentials as often as over prompts.
		reason := err.Error()
		var refusal *gateway.GovernanceRefusal
		if errors.As(err, &refusal) {
			reason = refusal.Code
		}
		var failure *gateway.RewriteFailure
		if errors.As(err, &failure) {
			reason = failure.Err.Error()
		}
		http.Error(w, "governance rewrite could not apply: "+reason, http.StatusInternalServerError)
		return body, false
	}
	// Applied and skipped stages are both prefixed, and a tag stage is not.
	//
	// The three live in one list and mean three different things: a tag is a
	// label a matching rule attached, "rewrite_applied:" says a field was set,
	// and "rewrite_skipped:" says it was declared and did not run. Leaving
	// rewrites as bare names would make the ledger show "fast-route" and
	// "ask-for-usage" side by side with nothing to tell a label from an edit.
	for _, name := range result.Applied {
		decision.Tags = append(decision.Tags, governanceAppliedPrefix+name)
	}
	for _, name := range result.Skipped {
		decision.Tags = append(decision.Tags, governanceSkipPrefix+name)
	}
	return result.Body, true
}

// governanceSkipNonJSON tags a request whose body shape a rewrite stage cannot
// edit. The tag is the difference between "no rule matched" and "a rule was
// configured but this body has no fields", and only the ledger can tell them
// apart afterwards.
const governanceSkipNonJSON = "rewrite_skipped_non_json"

// governanceSkipPrefix tags a rewrite stage that was declared skip and could not
// apply to this body. The tag says "declared, did not run", which is a different
// fact from "never declared" and from "ran".
const governanceSkipPrefix = "rewrite_skipped:"

// governanceAppliedPrefix tags a rewrite stage that changed the body. The ledger
// carries plain tag labels and prefixed rewrite outcomes in one list, so the
// prefix is what separates "this rule labelled the request" from "this rule
// edited it".
const governanceAppliedPrefix = "rewrite_applied:"

// governanceTaggedByPrefix names the stage that attached a label. The label
// value alone does not identify the rule, and a ledger that cannot name the rule
// cannot tell an operator what to edit.
const governanceTaggedByPrefix = "tagged_by:"

// rewriteStages returns the declared stages that rewrite a body. It is used to
// decide whether a non-JSON body carries a skip tag, so it must not apply the
// paused-plane rule differently from ApplyRewrites: both read the same list.
func (s *Server) rewriteStages() []gateway.StageConfig {
	out := make([]gateway.StageConfig, 0, len(s.stages))
	for _, stage := range s.stages {
		if stage.Kind == gateway.KindRewrite {
			out = append(out, stage)
		}
	}
	return out
}
